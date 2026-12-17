package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/inis-io/aide/licence/apis"
	"github.com/inis-io/aide/licence/apis/country"
	"github.com/inis-io/aide/licence/apis/lunar"
	"github.com/inis-io/aide/licence/apis/oauth"
	"github.com/inis-io/aide/licence/apis/postcode"
	apisv1 "github.com/inis-io/aide/licence/proto/apis/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// 扩展能力 typed SDK 双协议同组用例：同一组断言分别跑 HTTP（httptest）与 gRPC（bufconn），
// 覆盖 20 个动作的请求体/路由/显式幂等键/出参字段与业务错误跨协议等价。

type apisExtRequest struct {
	method    string
	path      string
	requestId string
}

type apisExtFake struct {
	t       *testing.T
	mu      sync.Mutex
	fail    string
	failMsg string
	reqs    []apisExtRequest
	bodies  map[string]any
}

func newApisExtFake(t *testing.T) *apisExtFake {
	return &apisExtFake{t: t, bodies: map[string]any{}}
}

func (this *apisExtFake) record(method, path, requestId string) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.reqs = append(this.reqs, apisExtRequest{method: method, path: path, requestId: requestId})
}

func (this *apisExtFake) recordBody(path string, body any) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.bodies[path] = body
}

func (this *apisExtFake) bodyOf(path string) any {
	this.mu.Lock()
	defer this.mu.Unlock()
	return this.bodies[path]
}

func (this *apisExtFake) setFailure(code, msg string) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.fail, this.failMsg = code, msg
}

func (this *apisExtFake) failureState() (string, string) {
	this.mu.Lock()
	defer this.mu.Unlock()
	return this.fail, this.failMsg
}

func (this *apisExtFake) lastRequest(t *testing.T) apisExtRequest {
	t.Helper()
	this.mu.Lock()
	defer this.mu.Unlock()
	if len(this.reqs) == 0 {
		t.Fatalf("假平台未收到任何请求")
	}
	return this.reqs[len(this.reqs)-1]
}

func (this *apisExtFake) ok(writer http.ResponseWriter, result any, requestId string) {
	raw, err := json.Marshal(map[string]any{
		"code": 0, "msg": "ok",
		"data": map[string]any{"result": result, "receipt": apisCannedReceiptOf(requestId)},
	})
	if err != nil {
		writer.WriteHeader(http.StatusInternalServerError)
		return
	}
	writer.Header().Set("Content-Type", "application/json")
	_, _ = writer.Write(raw)
}

func (this *apisExtFake) failResponse(writer http.ResponseWriter) {
	code, message := this.failureState()
	raw, _ := json.Marshal(map[string]any{"code": code, "msg": message})
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(apis.HTTPStatusByCode(code))
	_, _ = writer.Write(raw)
}

func (this *apisExtFake) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	body, _ := io.ReadAll(request.Body)
	requestId := request.Header.Get(apisRequestIDHeader)
	this.record(request.Method, request.URL.Path, requestId)
	if code, _ := this.failureState(); code != "" {
		this.failResponse(writer)
		return
	}
	path := request.URL.Path
	switch path {
	case "/api/v1/apis/cn-workday/check":
		var input apisWorkdayCheckBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"date": input.Date, "year": 2051, "weekday": 1, "isWorkday": false, "isHoliday": true,
			"isWeekend": false, "name": "元旦",
		}, requestId)
	case "/api/v1/apis/cn-workday/next":
		var input apisWorkdayNextBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{"date": input.Date, "resultDate": "2051-01-04"}, requestId)
	case "/api/v1/apis/cn-workday/add":
		var input apisWorkdayAddBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{"date": input.Date, "days": input.Days, "resultDate": "2051-01-04"}, requestId)
	case "/api/v1/apis/cn-workday/diff":
		var input apisWorkdayDiffBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"startDate": input.StartDate, "endDate": input.EndDate, "days": 7, "workdays": 3, "restDays": 4,
		}, requestId)
	case "/api/v1/apis/uscc-validate/validate":
		var input apisUSCCCodeBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{"code": input.Code, "valid": true, "reason": ""}, requestId)
	case "/api/v1/apis/uscc-validate/parse":
		var input apisUSCCCodeBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, usccParseCanned(input.Code), requestId)
	case "/api/v1/apis/id-card/validate":
		var input apisIDCardBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{"masked": "340********0014", "valid": true, "reason": ""}, requestId)
	case "/api/v1/apis/id-card/parse":
		var input apisIDCardBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, idCardParseCanned(), requestId)
	case "/api/v1/apis/cn-postcode/lookup":
		var input apisPostcodeLookupBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{"postcode": input.Postcode, "regions": []any{postcodeEntryCanned()}}, requestId)
	case "/api/v1/apis/cn-postcode/adcode":
		var input apisPostcodeAdcodeBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, postcodeEntryCanned(), requestId)
	case "/api/v1/apis/cn-postcode/search":
		var input apisPostcodeSearchBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"keyword": input.Keyword, "truncated": input.Limit == 1, "entries": []any{postcodeEntryCanned()},
		}, requestId)
	case "/api/v1/apis/cn-lunar/convert":
		var input apisLunarConvertBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{"solar": lunarSolarCanned(), "lunar": lunarInfoCanned()}, requestId)
	case "/api/v1/apis/cn-lunar/day":
		var input apisLunarDayBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"solar": lunarSolarCanned(), "lunar": lunarInfoCanned(), "solarTerm": "立春",
			"lunarFestivals": []string{"春节"},
		}, requestId)
	case "/api/v1/apis/cn-lunar/terms":
		var input apisLunarTermsBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"year": input.Year, "terms": []map[string]any{
				{"name": "小寒", "date": "2025-01-05"}, {"name": "立春", "date": "2025-02-03"},
			},
		}, requestId)
	case "/api/v1/apis/country-info/lookup":
		var input apisCountryLookupBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, countryCanned(), requestId)
	case "/api/v1/apis/country-info/search":
		var input apisCountrySearchBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"keyword": input.Keyword, "total": 1, "truncated": input.Limit == 1,
			"countries": []any{countryCanned()},
		}, requestId)
	case "/api/v1/apis/country-info/list":
		var input apisCountryListBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"continent": "AS", "total": 1, "countries": []any{countryCanned()},
		}, requestId)
	case "/api/v1/apis/phone-locate/lookup":
		var input apisPhoneLookupBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"phoneMasked": "138****8000", "prefix": "1380013", "province": "北京", "city": "北京",
			"zipCode": "100000", "areaCode": "010", "carrier": "中国移动", "carrierCode": 1,
		}, requestId)
	case "/api/v1/apis/site-check/check":
		var input apisSiteCheckBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"url": input.URL, "finalUrl": input.URL, "ok": true, "statusCode": 200, "statusText": "OK",
			"latencyMs": 120, "redirects": []string{}, "contentType": "text/html", "server": "cloudflare",
			"contentLength": -1, "protocol": "HTTP/2.0",
			"tls": map[string]any{
				"enabled": true, "valid": true, "version": "TLS 1.3", "issuer": "Test CA",
				"subject": "example.com", "expiresAt": "2027-02-22T23:53:08Z", "daysRemaining": 67,
			},
		}, requestId)
	case "/api/v1/apis/ua-parse/parse":
		var input apisUAParseBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"ua":       input.UA,
			"browser":  map[string]any{"name": "Chrome", "version": "126.0.0.0"},
			"os":       map[string]any{"name": "Windows", "version": "10"},
			"engine":   map[string]any{"name": "AppleWebKit", "version": "537.36"},
			"platform": "Windows", "mobile": false, "bot": false,
		}, requestId)
	case "/api/v1/apis/oauth-login/providers":
		this.recordBody(path, map[string]any{})
		this.ok(writer, map[string]any{"providers": []map[string]any{
			{"provider": "qq", "name": "QQ", "enabled": true, "configured": true, "available": true,
				"supportsUnionId": true, "scopes": []string{"get_user_info"}},
		}}, requestId)
	case "/api/v1/apis/oauth-login/authorize":
		var input apisOAuthAuthorizeBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"authorizeUrl": "https://graph.qq.com/oauth2.0/authorize?state=" + input.State,
			"state":        input.State, "expiresAt": int64(1786000000000),
		}, requestId)
	case "/api/v1/apis/oauth-login/exchange":
		var input apisOAuthExchangeBody
		_ = json.Unmarshal(body, &input)
		this.recordBody(path, input)
		this.ok(writer, map[string]any{
			"provider": "qq", "openId": "QQ-OPENID", "unionId": "QQ-UNION", "nickname": "测试用户",
			"avatarUrl": "http://avatar", "gender": "male", "province": "浙江", "city": "杭州",
		}, requestId)
	default:
		writer.WriteHeader(http.StatusNotFound)
	}
}

func usccParseCanned(code string) map[string]any {
	return map[string]any{
		"code": code, "registrationAuthority": "9", "registrationAuthorityName": "工商",
		"entityType": "1", "entityTypeName": "企业", "administrativeDivisionCode": "340102",
		"administrativeDivision": "瑶海区", "regionPath": []string{"安徽省", "合肥市", "瑶海区"},
		"organizationCode": "MA2ABCDE1", "checkCode": "T",
	}
}

func idCardParseCanned() map[string]any {
	return map[string]any{
		"masked": "340********0014", "birthDate": "1990-01-01", "age": 36,
		"gender": "male", "genderName": "男", "sequenceCode": "001", "checkCode": "4",
		"regionCode": "340102", "regionName": "瑶海区", "regionPath": []string{"安徽省", "合肥市", "瑶海区"},
	}
}

func postcodeEntryCanned() map[string]any {
	return map[string]any{
		"adcode": "340102", "province": "安徽省", "city": "合肥市", "district": "瑶海区",
		"postcode": "230011", "pinyin": "yao hai",
	}
}

func lunarSolarCanned() map[string]any {
	return map[string]any{
		"date": "2025-07-25", "year": 2025, "month": 7, "day": 25, "weekday": 5, "weekdayName": "周五",
	}
}

func lunarInfoCanned() map[string]any {
	return map[string]any{
		"year": 2025, "month": 6, "day": 1, "monthName": "闰六月", "dayName": "初一",
		"isLeapMonth": true, "yearGanZhi": "乙巳", "zodiac": "蛇", "dayGanZhi": "乙未",
	}
}

func countryCanned() map[string]any {
	return map[string]any{
		"alpha2": "CN", "alpha3": "CHN", "numeric": "156", "name": "China", "nameZh": "中国",
		"native": "中国", "capital": "Beijing", "continent": "AS", "continentName": "亚洲",
		"phoneCode": "+86", "currencies": []string{"CNY"}, "languages": []string{"zh"},
	}
}

// ============================= gRPC 假平台 =============================

type apisExtGRPCServer struct {
	apisv1.UnimplementedApisRuntimeServiceServer
	t    *testing.T
	fake *apisExtFake
}

func (this *apisExtGRPCServer) record(ctx context.Context, path string) {
	requestId := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		requestId = metadataFirst(md, "x-request-id")
	}
	this.fake.record(http.MethodPost, path, requestId)
}

func (this *apisExtGRPCServer) failure() error {
	code, message := this.fake.failureState()
	if code == "" {
		return nil
	}
	st := status.New(apisCannedGRPCCode(code), message)
	detailed, err := st.WithDetails(&errdetails.ErrorInfo{Reason: code})
	if err != nil {
		return st.Err()
	}
	return detailed.Err()
}

func (this *apisExtGRPCServer) receipt(ctx context.Context) *apisv1.Receipt {
	requestId := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		requestId = metadataFirst(md, "x-request-id")
	}
	return apisCannedReceiptProto(apisCannedReceiptOf(requestId))
}

func (this *apisExtGRPCServer) WorkdayCheck(ctx context.Context, request *apisv1.WorkdayCheckRequest) (*apisv1.WorkdayCheckResponse, error) {
	this.record(ctx, "/api/v1/apis/cn-workday/check")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/cn-workday/check", apisWorkdayCheckBody{Date: request.GetDate()})
	return &apisv1.WorkdayCheckResponse{
		Result: &apisv1.WorkdayCheckResult{
			Date: request.GetDate(), Year: 2051, Weekday: 1, IsHoliday: true, Name: "元旦",
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) WorkdayNext(ctx context.Context, request *apisv1.WorkdayNextRequest) (*apisv1.WorkdayNextResponse, error) {
	this.record(ctx, "/api/v1/apis/cn-workday/next")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/cn-workday/next", apisWorkdayNextBody{Date: request.GetDate(), IncludeSelf: request.GetIncludeSelf()})
	return &apisv1.WorkdayNextResponse{
		Result:  &apisv1.WorkdayNextResult{Date: request.GetDate(), ResultDate: "2051-01-04"},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) WorkdayAdd(ctx context.Context, request *apisv1.WorkdayAddRequest) (*apisv1.WorkdayAddResponse, error) {
	this.record(ctx, "/api/v1/apis/cn-workday/add")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/cn-workday/add", apisWorkdayAddBody{Date: request.GetDate(), Days: int(request.GetDays())})
	return &apisv1.WorkdayAddResponse{
		Result:  &apisv1.WorkdayAddResult{Date: request.GetDate(), Days: request.GetDays(), ResultDate: "2051-01-04"},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) WorkdayDiff(ctx context.Context, request *apisv1.WorkdayDiffRequest) (*apisv1.WorkdayDiffResponse, error) {
	this.record(ctx, "/api/v1/apis/cn-workday/diff")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/cn-workday/diff", apisWorkdayDiffBody{StartDate: request.GetStartDate(), EndDate: request.GetEndDate()})
	return &apisv1.WorkdayDiffResponse{
		Result: &apisv1.WorkdayDiffResult{
			StartDate: request.GetStartDate(), EndDate: request.GetEndDate(), Days: 7, Workdays: 3, RestDays: 4,
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) USCCValidate(ctx context.Context, request *apisv1.USCCValidateRequest) (*apisv1.USCCValidateResponse, error) {
	this.record(ctx, "/api/v1/apis/uscc-validate/validate")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/uscc-validate/validate", apisUSCCCodeBody{Code: request.GetCode()})
	return &apisv1.USCCValidateResponse{
		Result:  &apisv1.USCCValidateResult{Code: request.GetCode(), Valid: true},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) USCCParse(ctx context.Context, request *apisv1.USCCParseRequest) (*apisv1.USCCParseResponse, error) {
	this.record(ctx, "/api/v1/apis/uscc-validate/parse")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/uscc-validate/parse", apisUSCCCodeBody{Code: request.GetCode()})
	return &apisv1.USCCParseResponse{
		Result: &apisv1.USCCParseResult{
			Code: request.GetCode(), RegistrationAuthority: "9", RegistrationAuthorityName: "工商",
			EntityType: "1", EntityTypeName: "企业", AdministrativeDivisionCode: "340102",
			AdministrativeDivision: "瑶海区", RegionPath: []string{"安徽省", "合肥市", "瑶海区"},
			OrganizationCode: "MA2ABCDE1", CheckCode: "T",
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) IDCardValidate(ctx context.Context, request *apisv1.IDCardValidateRequest) (*apisv1.IDCardValidateResponse, error) {
	this.record(ctx, "/api/v1/apis/id-card/validate")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/id-card/validate", apisIDCardBody{IDCard: request.GetIdCard()})
	return &apisv1.IDCardValidateResponse{
		Result:  &apisv1.IDCardValidateResult{Masked: "340********0014", Valid: true},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) IDCardParse(ctx context.Context, request *apisv1.IDCardParseRequest) (*apisv1.IDCardParseResponse, error) {
	this.record(ctx, "/api/v1/apis/id-card/parse")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/id-card/parse", apisIDCardBody{IDCard: request.GetIdCard()})
	return &apisv1.IDCardParseResponse{
		Result: &apisv1.IDCardParseResult{
			Masked: "340********0014", BirthDate: "1990-01-01", Age: 36,
			Gender: "male", GenderName: "男", SequenceCode: "001", CheckCode: "4",
			RegionCode: "340102", RegionName: "瑶海区", RegionPath: []string{"安徽省", "合肥市", "瑶海区"},
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func apisExtPostcodeEntryProto() *apisv1.PostcodeEntry {
	return &apisv1.PostcodeEntry{
		Adcode: "340102", Province: "安徽省", City: "合肥市", District: "瑶海区",
		Postcode: "230011", Pinyin: "yao hai",
	}
}

func (this *apisExtGRPCServer) PostcodeLookup(ctx context.Context, request *apisv1.PostcodeLookupRequest) (*apisv1.PostcodeLookupResponse, error) {
	this.record(ctx, "/api/v1/apis/cn-postcode/lookup")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/cn-postcode/lookup", apisPostcodeLookupBody{Postcode: request.GetPostcode()})
	return &apisv1.PostcodeLookupResponse{
		Result:  &apisv1.PostcodeLookupResult{Postcode: request.GetPostcode(), Regions: []*apisv1.PostcodeEntry{apisExtPostcodeEntryProto()}},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) PostcodeAdcode(ctx context.Context, request *apisv1.PostcodeAdcodeRequest) (*apisv1.PostcodeAdcodeResponse, error) {
	this.record(ctx, "/api/v1/apis/cn-postcode/adcode")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/cn-postcode/adcode", apisPostcodeAdcodeBody{Adcode: request.GetAdcode()})
	return &apisv1.PostcodeAdcodeResponse{Result: apisExtPostcodeEntryProto(), Receipt: this.receipt(ctx)}, nil
}

func (this *apisExtGRPCServer) PostcodeSearch(ctx context.Context, request *apisv1.PostcodeSearchRequest) (*apisv1.PostcodeSearchResponse, error) {
	this.record(ctx, "/api/v1/apis/cn-postcode/search")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/cn-postcode/search", apisPostcodeSearchBody{Keyword: request.GetKeyword(), Limit: int(request.GetLimit())})
	return &apisv1.PostcodeSearchResponse{
		Result: &apisv1.PostcodeSearchResult{
			Keyword: request.GetKeyword(), Truncated: request.GetLimit() == 1,
			Entries: []*apisv1.PostcodeEntry{apisExtPostcodeEntryProto()},
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func apisExtLunarSolarProto() *apisv1.LunarSolarInfo {
	return &apisv1.LunarSolarInfo{
		Date: "2025-07-25", Year: 2025, Month: 7, Day: 25, Weekday: 5, WeekdayName: "周五",
	}
}

func apisExtLunarInfoProto() *apisv1.LunarInfo {
	return &apisv1.LunarInfo{
		Year: 2025, Month: 6, Day: 1, MonthName: "闰六月", DayName: "初一",
		IsLeapMonth: true, YearGanZhi: "乙巳", Zodiac: "蛇", DayGanZhi: "乙未",
	}
}

func (this *apisExtGRPCServer) LunarConvert(ctx context.Context, request *apisv1.LunarConvertRequest) (*apisv1.LunarConvertResponse, error) {
	this.record(ctx, "/api/v1/apis/cn-lunar/convert")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/cn-lunar/convert", apisLunarConvertBody{
		Date: request.GetDate(), LunarYear: int(request.GetLunarYear()), LunarMonth: int(request.GetLunarMonth()),
		LunarDay: int(request.GetLunarDay()), IsLeapMonth: request.GetIsLeapMonth(),
	})
	return &apisv1.LunarConvertResponse{
		Result:  &apisv1.LunarConvertResult{Solar: apisExtLunarSolarProto(), Lunar: apisExtLunarInfoProto()},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) LunarDay(ctx context.Context, request *apisv1.LunarDayRequest) (*apisv1.LunarDayResponse, error) {
	this.record(ctx, "/api/v1/apis/cn-lunar/day")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/cn-lunar/day", apisLunarDayBody{Date: request.GetDate()})
	return &apisv1.LunarDayResponse{
		Result: &apisv1.LunarDayResult{
			Solar: apisExtLunarSolarProto(), Lunar: apisExtLunarInfoProto(), SolarTerm: "立春",
			LunarFestivals: []string{"春节"},
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) LunarTerms(ctx context.Context, request *apisv1.LunarTermsRequest) (*apisv1.LunarTermsResponse, error) {
	this.record(ctx, "/api/v1/apis/cn-lunar/terms")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/cn-lunar/terms", apisLunarTermsBody{Year: int(request.GetYear())})
	return &apisv1.LunarTermsResponse{
		Result: &apisv1.LunarTermsResult{
			Year: request.GetYear(),
			Terms: []*apisv1.LunarSolarTerm{
				{Name: "小寒", Date: "2025-01-05"}, {Name: "立春", Date: "2025-02-03"},
			},
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func apisExtCountryProto() *apisv1.CountryInfo {
	return &apisv1.CountryInfo{
		Alpha2: "CN", Alpha3: "CHN", Numeric: "156", Name: "China", NameZh: "中国",
		Native: "中国", Capital: "Beijing", Continent: "AS", ContinentName: "亚洲",
		PhoneCode: "+86", Currencies: []string{"CNY"}, Languages: []string{"zh"},
	}
}

func (this *apisExtGRPCServer) CountryLookup(ctx context.Context, request *apisv1.CountryLookupRequest) (*apisv1.CountryLookupResponse, error) {
	this.record(ctx, "/api/v1/apis/country-info/lookup")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/country-info/lookup", apisCountryLookupBody{Code: request.GetCode()})
	return &apisv1.CountryLookupResponse{Result: apisExtCountryProto(), Receipt: this.receipt(ctx)}, nil
}

func (this *apisExtGRPCServer) CountrySearch(ctx context.Context, request *apisv1.CountrySearchRequest) (*apisv1.CountrySearchResponse, error) {
	this.record(ctx, "/api/v1/apis/country-info/search")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/country-info/search", apisCountrySearchBody{Keyword: request.GetKeyword(), Limit: int(request.GetLimit())})
	return &apisv1.CountrySearchResponse{
		Result: &apisv1.CountrySearchResult{
			Keyword: request.GetKeyword(), Total: 1, Truncated: request.GetLimit() == 1,
			Countries: []*apisv1.CountryInfo{apisExtCountryProto()},
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) CountryList(ctx context.Context, request *apisv1.CountryListRequest) (*apisv1.CountryListResponse, error) {
	this.record(ctx, "/api/v1/apis/country-info/list")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/country-info/list", apisCountryListBody{Continent: request.GetContinent()})
	return &apisv1.CountryListResponse{
		Result: &apisv1.CountryListResult{
			Continent: "AS", Total: 1, Countries: []*apisv1.CountryInfo{apisExtCountryProto()},
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) PhoneLookup(ctx context.Context, request *apisv1.PhoneLookupRequest) (*apisv1.PhoneLookupResponse, error) {
	this.record(ctx, "/api/v1/apis/phone-locate/lookup")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/phone-locate/lookup", apisPhoneLookupBody{Phone: request.GetPhone()})
	return &apisv1.PhoneLookupResponse{
		Result: &apisv1.PhoneLookupResult{
			PhoneMasked: "138****8000", Prefix: "1380013", Province: "北京", City: "北京",
			ZipCode: "100000", AreaCode: "010", Carrier: "中国移动", CarrierCode: 1,
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) SiteCheck(ctx context.Context, request *apisv1.SiteCheckRequest) (*apisv1.SiteCheckResponse, error) {
	this.record(ctx, "/api/v1/apis/site-check/check")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/site-check/check", apisSiteCheckBody{URL: request.GetUrl()})
	return &apisv1.SiteCheckResponse{
		Result: &apisv1.SiteCheckResult{
			Url: request.GetUrl(), FinalUrl: request.GetUrl(), Ok: true, StatusCode: 200, StatusText: "OK",
			LatencyMs: 120, Redirects: []string{}, ContentType: "text/html", Server: "cloudflare",
			ContentLength: -1, Protocol: "HTTP/2.0",
			Tls: &apisv1.SiteTLSInfo{
				Enabled: true, Valid: true, Version: "TLS 1.3", Issuer: "Test CA",
				Subject: "example.com", ExpiresAt: "2027-02-22T23:53:08Z", DaysRemaining: 67,
			},
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) UAParse(ctx context.Context, request *apisv1.UAParseRequest) (*apisv1.UAParseResponse, error) {
	this.record(ctx, "/api/v1/apis/ua-parse/parse")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/ua-parse/parse", apisUAParseBody{UA: request.GetUa()})
	return &apisv1.UAParseResponse{
		Result: &apisv1.UAParseResult{
			Ua:       request.GetUa(),
			Browser:  &apisv1.UABrowserInfo{Name: "Chrome", Version: "126.0.0.0"},
			Os:       &apisv1.UAOSInfo{Name: "Windows", Version: "10"},
			Engine:   &apisv1.UAEngineInfo{Name: "AppleWebKit", Version: "537.36"},
			Platform: "Windows",
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) OAuthProviders(ctx context.Context, request *apisv1.OAuthProvidersRequest) (*apisv1.OAuthProvidersResponse, error) {
	this.record(ctx, "/api/v1/apis/oauth-login/providers")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/oauth-login/providers", map[string]any{})
	return &apisv1.OAuthProvidersResponse{
		Result: &apisv1.OAuthProvidersResult{Providers: []*apisv1.OAuthProviderInfo{{
			Provider: "qq", Name: "QQ", Enabled: true, Configured: true, Available: true,
			SupportsUnionId: true, Scopes: []string{"get_user_info"},
		}}},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) OAuthAuthorize(ctx context.Context, request *apisv1.OAuthAuthorizeRequest) (*apisv1.OAuthAuthorizeResponse, error) {
	this.record(ctx, "/api/v1/apis/oauth-login/authorize")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/oauth-login/authorize", apisOAuthAuthorizeBody{
		Provider: request.GetProvider(), RedirectUri: request.GetRedirectUri(), State: request.GetState(),
	})
	return &apisv1.OAuthAuthorizeResponse{
		Result: &apisv1.OAuthAuthorizeResult{
			AuthorizeUrl: "https://graph.qq.com/oauth2.0/authorize?state=" + request.GetState(),
			State:        request.GetState(), ExpiresAt: 1786000000000,
		},
		Receipt: this.receipt(ctx),
	}, nil
}

func (this *apisExtGRPCServer) OAuthExchange(ctx context.Context, request *apisv1.OAuthExchangeRequest) (*apisv1.OAuthExchangeResponse, error) {
	this.record(ctx, "/api/v1/apis/oauth-login/exchange")
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordBody("/api/v1/apis/oauth-login/exchange", apisOAuthExchangeBody{Ticket: request.GetTicket()})
	return &apisv1.OAuthExchangeResponse{
		Result: &apisv1.OAuthProfile{
			Provider: "qq", OpenId: "QQ-OPENID", UnionId: "QQ-UNION", Nickname: "测试用户",
			AvatarUrl: "http://avatar", Gender: "male", Province: "浙江", City: "杭州",
		},
		Receipt: this.receipt(ctx),
	}, nil
}

// ============================= 客户端装配 =============================

func newApisExtHTTPClient(t *testing.T, fake *apisExtFake) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(server.Close)
	client, err := New(Options{
		ServerURL: server.URL, LicenseNo: "LIC-2026-000123", Salt: "apis-ext-test-salt",
		PublicKeys: map[string]string{"license-key-2026-01": "unused-in-apis-test"},
		StorageDir: t.TempDir(), Fingerprint: "apis-ext-test-fingerprint", HTTPTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New 失败：%v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	activateApisClient(t, client)
	return client
}

func newApisExtGRPCClient(t *testing.T, fake *apisExtFake) *Client {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	apisv1.RegisterApisRuntimeServiceServer(server, &apisExtGRPCServer{t: t, fake: fake})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatalf("bufconn 建连失败：%v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := &Client{options: Options{HTTPTimeout: 2 * time.Second}}
	activateApisClient(t, client)
	client.transport = &grpcRuntimeTransport{client: client, conn: conn, apis: apisv1.NewApisRuntimeServiceClient(conn)}
	client.Apis = apis.New(apisDoer{client: client})
	return client
}

func runApisExtDual(t *testing.T, run func(t *testing.T, fake *apisExtFake, client *Client)) {
	t.Helper()
	t.Run("http", func(t *testing.T) {
		fake := newApisExtFake(t)
		run(t, fake, newApisExtHTTPClient(t, fake))
	})
	t.Run("grpc", func(t *testing.T) {
		fake := newApisExtFake(t)
		run(t, fake, newApisExtGRPCClient(t, fake))
	})
}

func assertExtBody(t *testing.T, fake *apisExtFake, path string, want any) {
	t.Helper()
	if got := fake.bodyOf(path); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s 请求体不符：got=%+v want=%+v", path, got, want)
	}
	request := fake.lastRequest(t)
	if request.path != path {
		t.Fatalf("请求路径不符：%s（期望 %s）", request.path, path)
	}
}

// TestApisDualExtendedTyped - 20 个扩展 typed 方法双协议成功路径逐项验证。
func TestApisDualExtendedTyped(t *testing.T) {
	runApisExtDual(t, func(t *testing.T, fake *apisExtFake, client *Client) {
		ctx := context.Background()

		// 工作日
		wdCheck, receipt, err := client.Apis.Workday.Check(ctx, "2051-01-02", "req_wd")
		if err != nil || wdCheck.Year != 2051 || !wdCheck.IsHoliday || wdCheck.Name != "元旦" || receipt.RequestId != "req_wd" {
			t.Fatalf("Workday.Check 不符：%+v %+v %v", wdCheck, receipt, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/cn-workday/check", apisWorkdayCheckBody{Date: "2051-01-02"})
		wdNext, _, err := client.Apis.Workday.Next(ctx, "2051-01-01", true)
		if err != nil || wdNext.ResultDate != "2051-01-04" {
			t.Fatalf("Workday.Next 不符：%+v %v", wdNext, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/cn-workday/next", apisWorkdayNextBody{Date: "2051-01-01", IncludeSelf: true})
		wdAdd, _, err := client.Apis.Workday.Add(ctx, "2051-01-01", 3)
		if err != nil || wdAdd.Days != 3 || wdAdd.ResultDate != "2051-01-04" {
			t.Fatalf("Workday.Add 不符：%+v %v", wdAdd, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/cn-workday/add", apisWorkdayAddBody{Date: "2051-01-01", Days: 3})
		wdDiff, _, err := client.Apis.Workday.Diff(ctx, "2051-01-01", "2051-01-07")
		if err != nil || wdDiff.Days != 7 || wdDiff.Workdays != 3 || wdDiff.RestDays != 4 {
			t.Fatalf("Workday.Diff 不符：%+v %v", wdDiff, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/cn-workday/diff", apisWorkdayDiffBody{StartDate: "2051-01-01", EndDate: "2051-01-07"})

		// 统一社会信用代码
		usccValidate, _, err := client.Apis.USCC.Validate(ctx, "91340102MA2ABCDE1T")
		if err != nil || !usccValidate.Valid || usccValidate.Code != "91340102MA2ABCDE1T" {
			t.Fatalf("USCC.Validate 不符：%+v %v", usccValidate, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/uscc-validate/validate", apisUSCCCodeBody{Code: "91340102MA2ABCDE1T"})
		usccParse, _, err := client.Apis.USCC.Parse(ctx, "91340102MA2ABCDE1T")
		if err != nil || usccParse.RegistrationAuthority != "9" || usccParse.EntityTypeName != "企业" ||
			len(usccParse.RegionPath) != 3 || usccParse.OrganizationCode != "MA2ABCDE1" {
			t.Fatalf("USCC.Parse 不符：%+v %v", usccParse, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/uscc-validate/parse", apisUSCCCodeBody{Code: "91340102MA2ABCDE1T"})

		// 身份证号
		idValidate, _, err := client.Apis.IDCard.Validate(ctx, "340102199001010014")
		if err != nil || !idValidate.Valid || idValidate.Masked != "340********0014" {
			t.Fatalf("IDCard.Validate 不符：%+v %v", idValidate, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/id-card/validate", apisIDCardBody{IDCard: "340102199001010014"})
		idParse, _, err := client.Apis.IDCard.Parse(ctx, "340102199001010014")
		if err != nil || idParse.BirthDate != "1990-01-01" || idParse.GenderName != "男" ||
			idParse.RegionName != "瑶海区" || len(idParse.RegionPath) != 3 {
			t.Fatalf("IDCard.Parse 不符：%+v %v", idParse, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/id-card/parse", apisIDCardBody{IDCard: "340102199001010014"})

		// 邮政编码
		pcLookup, _, err := client.Apis.Postcode.Lookup(ctx, "230011")
		if err != nil || pcLookup.Postcode != "230011" || len(pcLookup.Regions) != 1 || pcLookup.Regions[0].District != "瑶海区" {
			t.Fatalf("Postcode.Lookup 不符：%+v %v", pcLookup, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/cn-postcode/lookup", apisPostcodeLookupBody{Postcode: "230011"})
		pcAdcode, _, err := client.Apis.Postcode.Adcode(ctx, "340102000000")
		if err != nil || pcAdcode.Adcode != "340102" || pcAdcode.Postcode != "230011" {
			t.Fatalf("Postcode.Adcode 不符：%+v %v", pcAdcode, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/cn-postcode/adcode", apisPostcodeAdcodeBody{Adcode: "340102000000"})
		pcSearch, _, err := client.Apis.Postcode.Search(ctx, postcode.SearchInput{Keyword: "yaohai", Limit: 1})
		if err != nil || !pcSearch.Truncated || len(pcSearch.Entries) != 1 {
			t.Fatalf("Postcode.Search 不符：%+v %v", pcSearch, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/cn-postcode/search", apisPostcodeSearchBody{Keyword: "yaohai", Limit: 1})

		// 农历与节气
		convert, _, err := client.Apis.Lunar.Convert(ctx, lunar.ConvertInput{LunarYear: 2025, LunarMonth: 6, LunarDay: 1, IsLeapMonth: true})
		if err != nil || convert.Solar.Date != "2025-07-25" || !convert.Lunar.IsLeapMonth || convert.Lunar.MonthName != "闰六月" {
			t.Fatalf("Lunar.Convert 不符：%+v %v", convert, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/cn-lunar/convert", apisLunarConvertBody{LunarYear: 2025, LunarMonth: 6, LunarDay: 1, IsLeapMonth: true})
		day, _, err := client.Apis.Lunar.Day(ctx, "2025-02-03")
		if err != nil || day.SolarTerm != "立春" || len(day.LunarFestivals) != 1 {
			t.Fatalf("Lunar.Day 不符：%+v %v", day, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/cn-lunar/day", apisLunarDayBody{Date: "2025-02-03"})
		terms, _, err := client.Apis.Lunar.Terms(ctx, 2025)
		if err != nil || terms.Year != 2025 || len(terms.Terms) != 2 || terms.Terms[1].Name != "立春" {
			t.Fatalf("Lunar.Terms 不符：%+v %v", terms, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/cn-lunar/terms", apisLunarTermsBody{Year: 2025})

		// 国家/地区
		cn, _, err := client.Apis.Country.Lookup(ctx, "CN")
		if err != nil || cn.Alpha2 != "CN" || cn.NameZh != "中国" || cn.PhoneCode != "+86" {
			t.Fatalf("Country.Lookup 不符：%+v %v", cn, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/country-info/lookup", apisCountryLookupBody{Code: "CN"})
		countrySearch, _, err := client.Apis.Country.Search(ctx, country.SearchInput{Keyword: "中国", Limit: 1})
		if err != nil || !countrySearch.Truncated || countrySearch.Total != 1 || len(countrySearch.Countries) != 1 {
			t.Fatalf("Country.Search 不符：%+v %v", countrySearch, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/country-info/search", apisCountrySearchBody{Keyword: "中国", Limit: 1})
		countryList, _, err := client.Apis.Country.List(ctx, "亚洲")
		if err != nil || countryList.Continent != "AS" || countryList.Total != 1 || len(countryList.Countries) != 1 {
			t.Fatalf("Country.List 不符：%+v %v", countryList, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/country-info/list", apisCountryListBody{Continent: "亚洲"})

		// 手机号归属地
		phoneResult, _, err := client.Apis.Phone.Lookup(ctx, "13800138000")
		if err != nil || phoneResult.PhoneMasked != "138****8000" || phoneResult.Province != "北京" ||
			phoneResult.Carrier != "中国移动" || phoneResult.CarrierCode != 1 {
			t.Fatalf("Phone.Lookup 不符：%+v %v", phoneResult, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/phone-locate/lookup", apisPhoneLookupBody{Phone: "13800138000"})

		// 网站检测
		siteResult, _, err := client.Apis.SiteCheck.Check(ctx, "https://example.com/")
		if err != nil || !siteResult.OK || siteResult.StatusCode != 200 || siteResult.LatencyMs != 120 ||
			len(siteResult.Redirects) != 0 || siteResult.TLS == nil || !siteResult.TLS.Valid ||
			siteResult.TLS.Version != "TLS 1.3" || siteResult.TLS.DaysRemaining != 67 {
			t.Fatalf("SiteCheck.Check 不符：%+v %v", siteResult, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/site-check/check", apisSiteCheckBody{URL: "https://example.com/"})

		// UA 解析
		uaResult, _, err := client.Apis.UAParse.Parse(ctx, "Mozilla/5.0 Chrome/126.0.0.0")
		if err != nil || uaResult.Browser.Name != "Chrome" || uaResult.OS.Name != "Windows" ||
			uaResult.Engine.Name != "AppleWebKit" || uaResult.Platform != "Windows" || uaResult.Mobile || uaResult.Bot {
			t.Fatalf("UAParse.Parse 不符：%+v %v", uaResult, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/ua-parse/parse", apisUAParseBody{UA: "Mozilla/5.0 Chrome/126.0.0.0"})
	})
}

// TestApisDualOAuthTyped - 双协议三方授权登录 typed：Providers / Authorize / Exchange 请求体、路由、回执与出参一致。
func TestApisDualOAuthTyped(t *testing.T) {
	runApisExtDual(t, func(t *testing.T, fake *apisExtFake, client *Client) {
		ctx := context.Background()
		providers, receipt, err := client.Apis.OAuth.Providers(ctx, "req_oauth_providers")
		if err != nil || len(providers.Providers) != 1 || providers.Providers[0].Provider != "qq" ||
			!providers.Providers[0].Available || receipt.RequestId != "req_oauth_providers" {
			t.Fatalf("OAuth.Providers 不符：%+v %+v %v", providers, receipt, err)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodPost || request.path != "/api/v1/apis/oauth-login/providers" ||
			request.requestId != "req_oauth_providers" {
			t.Fatalf("Providers 请求不符：%+v", request)
		}

		auth, receipt, err := client.Apis.OAuth.Authorize(ctx, oauth.AuthorizeInput{
			Provider: oauth.ProviderQQ, RedirectUri: "https://app.example.com/cb", State: "customer-state",
		}, "req_oauth_authorize")
		if err != nil || auth.State != "customer-state" || auth.ExpiresAt != 1786000000000 ||
			auth.AuthorizeUrl == "" || receipt.RequestId != "req_oauth_authorize" {
			t.Fatalf("OAuth.Authorize 不符：%+v %+v %v", auth, receipt, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/oauth-login/authorize", apisOAuthAuthorizeBody{
			Provider: "qq", RedirectUri: "https://app.example.com/cb", State: "customer-state",
		})

		profile, receipt, err := client.Apis.OAuth.Exchange(ctx, "ticket-1234567890abcdef", "req_oauth_exchange")
		if err != nil || profile.Provider != "qq" || profile.OpenId != "QQ-OPENID" ||
			profile.UnionId != "QQ-UNION" || profile.Nickname != "测试用户" || profile.Gender != "male" ||
			profile.Province != "浙江" || profile.City != "杭州" || receipt.RequestId != "req_oauth_exchange" {
			t.Fatalf("OAuth.Exchange 不符：%+v %+v %v", profile, receipt, err)
		}
		assertExtBody(t, fake, "/api/v1/apis/oauth-login/exchange", apisOAuthExchangeBody{Ticket: "ticket-1234567890abcdef"})
	})
}

// TestApisDualExtendedTypedBusinessError - 双协议业务错误等价：任一扩展 typed 路径失败时，
// HTTP 与 gRPC 均归一为同一 *apis.Error（Code/Message/HTTPStatus 一致）。
func TestApisDualExtendedTypedBusinessError(t *testing.T) {
	runApisExtDual(t, func(t *testing.T, fake *apisExtFake, client *Client) {
		fake.setFailure(apis.ErrorCodeNotFound, "扩展能力拒绝：NOT_FOUND")
		_, _, err := client.Apis.Country.Lookup(context.Background(), "ZZ")
		var apiErr *apis.Error
		if !errors.As(err, &apiErr) {
			t.Fatalf("应归一为 *apis.Error：%v", err)
		}
		if apiErr.Code != apis.ErrorCodeNotFound || apiErr.Message != "扩展能力拒绝：NOT_FOUND" ||
			apiErr.HTTPStatus != http.StatusNotFound {
			t.Fatalf("业务错误不符：%+v", apiErr)
		}
	})
}
