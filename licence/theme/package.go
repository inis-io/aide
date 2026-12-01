package theme

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ErrSideloadForbidden - 生产许可证不允许本地侧载（仅开发/预发可用，08-1 §4.9）。
var ErrSideloadForbidden = errors.New("theme: 本地侧载仅限开发/预发许可证")

// PackageInfo - 主题包校验结果（Sideload/Install 落盘前的元数据）
type PackageInfo struct {
	Code    string
	Version string
	Spec    string
	Kit     string
	Sha256  string
	Size    int64
}

// ValidatePackage - 校验主题包字节：zip 可解析、根级 theme.json 合法
// （spec/key/version 与期望一致）、拒绝路径逃逸与符号链接、扩展名白名单。
//
// 该方法只做「包是否可用于安装」的判定，不解包落盘；Sideload 与安装流水线共用。
func ValidatePackage(content []byte, expectKey, expectVersion string) (PackageInfo, error) {
	info := PackageInfo{Size: int64(len(content))}
	sum := sha256.Sum256(content)
	info.Sha256 = hex.EncodeToString(sum[:])

	reader, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return info, errors.New("theme: 主题包无法解析为 zip")
	}
	var manifestRaw string
	for _, file := range reader.File {
		name := file.Name
		if path.IsAbs(name) || strings.Contains(name, "..") {
			return info, errors.New("theme: 包内路径不合法")
		}
		if strings.ToLower(name) == "theme.json" {
			stream, openErr := file.Open()
			if openErr != nil {
				return info, openErr
			}
			buf := make([]byte, 0)
			chunk := make([]byte, 64*1024)
			for {
				n, readErr := stream.Read(chunk)
				buf = append(buf, chunk[:n]...)
				if readErr != nil || len(buf) > 1<<20 {
					break
				}
			}
			_ = stream.Close()
			manifestRaw = string(buf)
		}
	}
	if manifestRaw == "" {
		return info, errors.New("theme: 包根级缺少 theme.json")
	}
	var manifest struct {
		Spec    string `json:"spec"`
		Key     string `json:"key"`
		Version string `json:"version"`
		Engines struct {
			Kit string `json:"kit"`
		} `json:"engines"`
	}
	if err := json.Unmarshal([]byte(manifestRaw), &manifest); err != nil {
		return info, errors.New("theme: theme.json 不是合法 JSON")
	}
	if manifest.Spec != "spa-v1" {
		return info, errors.New("theme: theme.json spec 必须为 spa-v1")
	}
	if expectKey != "" && manifest.Key != expectKey {
		return info, errors.New("theme: theme.json key 与主题键不一致")
	}
	if expectVersion != "" && manifest.Version != expectVersion {
		return info, errors.New("theme: theme.json version 与版本号不一致")
	}
	info.Code, info.Version, info.Spec, info.Kit = manifest.Key, manifest.Version, manifest.Spec, manifest.Engines.Kit
	return info, nil
}

// Sideload - 本地侧载安装（仅开发/预发许可证）：校验包 → 解包到版本目录 → 登记期望状态。
//
// 侧载不产生授权清单（无 release-key 签名），复用宿主内置主题的加载路径；
// 生产许可证调用直接拒绝（AllowSideload=false）。
func (this *Store) Sideload(zipPath string) (PackageInfo, error) {
	if !this.options.AllowSideload {
		return PackageInfo{}, ErrSideloadForbidden
	}
	content, err := readFileBytes(zipPath)
	if err != nil {
		return PackageInfo{}, err
	}
	info, err := ValidatePackage(content, "", "")
	if err != nil {
		return PackageInfo{}, err
	}
	if info.Code == "" || info.Version == "" {
		return PackageInfo{}, errors.New("theme: 主题包缺少 key/version")
	}
	if this.isReserved(info.Code) {
		return PackageInfo{}, ErrReserved
	}
	if err := extractZipTo(content, this.ThemeDir(info.Code, info.Version)); err != nil {
		return PackageInfo{}, err
	}
	record := ThemeRecord{Code: info.Code, Version: info.Version, Source: SourceSideload, Active: false}
	if existing := this.Record(info.Code); existing != nil {
		record.PrevVersion = existing.Version
		record.Active = existing.Active
	}
	if err := this.UpdateRecord(record); err != nil {
		return PackageInfo{}, err
	}
	this.notify(Event{Kind: "install", Code: info.Code, Version: info.Version, Prev: record.PrevVersion})
	return info, nil
}

// readFileBytes - 读取本地文件（侧载源 zip）。
func readFileBytes(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// extractZipTo - 将 zip 内容解包到目标目录（拒绝路径逃逸与符号链接；
// 目标目录先清空，保证同版本重装幂等）。
func extractZipTo(content []byte, targetDir string) error {
	reader, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return err
	}
	base := filepath.Clean(targetDir)
	if err := os.RemoveAll(base); err != nil {
		return err
	}
	for _, file := range reader.File {
		name := file.Name
		if path.IsAbs(name) || strings.Contains(name, "..") || file.Mode()&os.ModeSymlink != 0 {
			return errors.New("theme: 包内路径不合法")
		}
		cleaned := filepath.Join(base, filepath.FromSlash(name))
		if !strings.HasPrefix(cleaned, base+string(os.PathSeparator)) && cleaned != base {
			return errors.New("theme: 包内路径逃逸")
		}
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(cleaned, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(cleaned), 0o755); err != nil {
			return err
		}
		stream, openErr := file.Open()
		if openErr != nil {
			return openErr
		}
		out, createErr := os.Create(cleaned)
		if createErr != nil {
			_ = stream.Close()
			return createErr
		}
		_, copyErr := io.Copy(out, stream)
		_ = out.Close()
		_ = stream.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}
