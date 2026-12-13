package apis

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// accountPath - 账户总览自助查询路径（protocol-matrix.yaml 第 5 行；只读，HTTP ↔ gRPC Account 一一对应）
const accountPath = "/api/v1/apis/account"

// AccountView - 账户总览（信封 data 本体；只读查询无计量回执，返回形态为 (AccountView, error)）。
// 单位口径与平台钱包模型一致：Balance/Frozen 为万分（1 元 = 10000），
// PointsBalance/PointsFrozen 为万分之一积分（1 积分 = 10000，保留 4 位小数）。
type AccountView struct {
	// Balance - 余额（万分）
	Balance int64 `json:"balance"`
	// Frozen - 预扣冻结金额（万分）
	Frozen int64 `json:"frozen"`
	// PointsBalance - 积分余额（万分之一积分）
	PointsBalance int64 `json:"pointsBalance"`
	// PointsFrozen - 积分预扣冻结（万分之一积分）
	PointsFrozen int64 `json:"pointsFrozen"`
	// Status - 账户状态：normal / frozen（风控冻结，冻结后禁止消费）
	Status string `json:"status"`
	// Avatar - 账号头像完整 URL（空 = 未设置，调用方回落默认图标）
	Avatar string `json:"avatar"`
}

// Account - 账户总览自助查询（只读：不占闸门、不计量、不收费，故无计量回执；
// 身份由许可证凭证推导，只能查自己——余额/积分与冻结、账户状态）。
/**
 * @param ctx context.Context - 调用上下文
 * @return AccountView - 账户总览（未开户时平台惰性建户，返回零值账户）
 * @return error - 业务拒绝为 *apis.Error，传输/网络错误原样返回
 * @example：
 * 	view, err := lic.Apis.Account(ctx)
 * 	fmt.Printf("余额 %.2f 元，积分 %.4f\n", float64(view.Balance)/10000, float64(view.PointsBalance)/10000)
 */
func (this *Client) Account(ctx context.Context) (AccountView, error) {

	// 只读调用：不下发调用级幂等键（requestId 传空）
	data, err := this.do(ctx, http.MethodGet, accountPath, nil, "")
	if err != nil {
		return AccountView{}, err
	}
	var view AccountView
	if err = json.Unmarshal(data, &view); err != nil {
		return AccountView{}, fmt.Errorf("apis: 账户总览响应解析失败：%w", err)
	}
	return view, nil
}
