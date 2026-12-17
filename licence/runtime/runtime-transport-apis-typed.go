package runtime

import apisv1 "github.com/inis-io/aide/licence/proto/apis/v1"

// API 商城扩展能力 typed 请求体与 proto 响应 → 信封 data 转换（与 HTTP 侧 JSON 字段级同构）。
// 本文件只做字段映射，不做业务逻辑：能力/动作/计量数由服务端固定，错误统一走 apisFailureEnvelope。

// ============================= typed 请求体（HTTP JSON 与 gRPC 请求同形） =============================

type apisWorkdayCheckBody struct {
	Date string `json:"date"`
}

type apisWorkdayNextBody struct {
	Date        string `json:"date"`
	IncludeSelf bool   `json:"includeSelf"`
}

type apisWorkdayAddBody struct {
	Date string `json:"date"`
	Days int    `json:"days"`
}

type apisWorkdayDiffBody struct {
	StartDate string `json:"startDate"`
	EndDate   string `json:"endDate"`
}

type apisUSCCCodeBody struct {
	Code string `json:"code"`
}

type apisIDCardBody struct {
	IDCard string `json:"idCard"`
}

type apisPostcodeLookupBody struct {
	Postcode string `json:"postcode"`
}

type apisPostcodeAdcodeBody struct {
	Adcode string `json:"adcode"`
}

type apisPostcodeSearchBody struct {
	Keyword string `json:"keyword"`
	Limit   int    `json:"limit"`
}

type apisLunarConvertBody struct {
	Date        string `json:"date"`
	LunarYear   int    `json:"lunarYear"`
	LunarMonth  int    `json:"lunarMonth"`
	LunarDay    int    `json:"lunarDay"`
	IsLeapMonth bool   `json:"isLeapMonth"`
}

type apisLunarDayBody struct {
	Date string `json:"date"`
}

type apisLunarTermsBody struct {
	Year int `json:"year"`
}

type apisCountryLookupBody struct {
	Code string `json:"code"`
}

type apisCountrySearchBody struct {
	Keyword string `json:"keyword"`
	Limit   int    `json:"limit"`
}

type apisCountryListBody struct {
	Continent string `json:"continent"`
}

type apisPhoneLookupBody struct {
	Phone string `json:"phone"`
}

type apisSiteCheckBody struct {
	URL string `json:"url"`
}

type apisUAParseBody struct {
	UA string `json:"ua"`
}

type apisOAuthAuthorizeBody struct {
	Provider    string `json:"provider"`
	RedirectUri string `json:"redirectUri"`
	State       string `json:"state"`
}

type apisOAuthExchangeBody struct {
	Ticket string `json:"ticket"`
}

// ============================= 响应数据转换 =============================

// apisResultEnvelope - 统一组装 {result, receipt}（result 为 nil 时保持 null）。
func apisResultEnvelope(result map[string]any, receipt *apisv1.Receipt) map[string]any {
	var payload any
	if result != nil {
		payload = result
	}
	return map[string]any{"result": payload, "receipt": apisReceiptMap(receipt)}
}

// ---- 工作日 ----

func apisWorkdayCheckData(response *apisv1.WorkdayCheckResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"date": result.GetDate(), "year": result.GetYear(), "weekday": result.GetWeekday(),
		"isWorkday": result.GetIsWorkday(), "isHoliday": result.GetIsHoliday(),
		"isWeekend": result.GetIsWeekend(), "name": result.GetName(),
	}, response.GetReceipt())
}

func apisWorkdayNextData(response *apisv1.WorkdayNextResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"date": result.GetDate(), "resultDate": result.GetResultDate(),
	}, response.GetReceipt())
}

func apisWorkdayAddData(response *apisv1.WorkdayAddResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"date": result.GetDate(), "days": result.GetDays(), "resultDate": result.GetResultDate(),
	}, response.GetReceipt())
}

func apisWorkdayDiffData(response *apisv1.WorkdayDiffResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"startDate": result.GetStartDate(), "endDate": result.GetEndDate(),
		"days": result.GetDays(), "workdays": result.GetWorkdays(), "restDays": result.GetRestDays(),
	}, response.GetReceipt())
}

// ---- 统一社会信用代码 ----

func apisUSCCValidateData(response *apisv1.USCCValidateResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"code": result.GetCode(), "valid": result.GetValid(), "reason": result.GetReason(),
	}, response.GetReceipt())
}

func apisUSCCParseData(response *apisv1.USCCParseResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"code": result.GetCode(), "registrationAuthority": result.GetRegistrationAuthority(),
		"registrationAuthorityName": result.GetRegistrationAuthorityName(),
		"entityType":                result.GetEntityType(), "entityTypeName": result.GetEntityTypeName(),
		"administrativeDivisionCode": result.GetAdministrativeDivisionCode(),
		"administrativeDivision":     result.GetAdministrativeDivision(),
		"regionPath":                 apisStringsData(result.GetRegionPath()),
		"organizationCode":           result.GetOrganizationCode(), "checkCode": result.GetCheckCode(),
	}, response.GetReceipt())
}

// ---- 身份证号 ----

func apisIDCardValidateData(response *apisv1.IDCardValidateResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"masked": result.GetMasked(), "valid": result.GetValid(), "reason": result.GetReason(),
	}, response.GetReceipt())
}

func apisIDCardParseData(response *apisv1.IDCardParseResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"masked": result.GetMasked(), "birthDate": result.GetBirthDate(), "age": result.GetAge(),
		"gender": result.GetGender(), "genderName": result.GetGenderName(),
		"sequenceCode": result.GetSequenceCode(), "checkCode": result.GetCheckCode(),
		"regionCode": result.GetRegionCode(), "regionName": result.GetRegionName(),
		"regionPath": apisStringsData(result.GetRegionPath()),
	}, response.GetReceipt())
}

// ---- 邮政编码 ----

func apisPostcodeEntryData(entry *apisv1.PostcodeEntry) map[string]any {
	if entry == nil {
		return map[string]any{}
	}
	return map[string]any{
		"adcode": entry.GetAdcode(), "province": entry.GetProvince(), "city": entry.GetCity(),
		"district": entry.GetDistrict(), "postcode": entry.GetPostcode(), "pinyin": entry.GetPinyin(),
	}
}

func apisPostcodeEntriesData(entries []*apisv1.PostcodeEntry) []map[string]any {
	items := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		items = append(items, apisPostcodeEntryData(entry))
	}
	return items
}

func apisPostcodeLookupData(response *apisv1.PostcodeLookupResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"postcode": result.GetPostcode(), "regions": apisPostcodeEntriesData(result.GetRegions()),
	}, response.GetReceipt())
}

func apisPostcodeAdcodeData(response *apisv1.PostcodeAdcodeResponse) map[string]any {
	return apisResultEnvelope(apisPostcodeEntryData(response.GetResult()), response.GetReceipt())
}

func apisPostcodeSearchData(response *apisv1.PostcodeSearchResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"keyword": result.GetKeyword(), "truncated": result.GetTruncated(),
		"entries": apisPostcodeEntriesData(result.GetEntries()),
	}, response.GetReceipt())
}

// ---- 农历与节气 ----

func apisLunarSolarData(info *apisv1.LunarSolarInfo) map[string]any {
	if info == nil {
		return map[string]any{}
	}
	return map[string]any{
		"date": info.GetDate(), "year": info.GetYear(), "month": info.GetMonth(),
		"day": info.GetDay(), "weekday": info.GetWeekday(), "weekdayName": info.GetWeekdayName(),
	}
}

func apisLunarInfoData(info *apisv1.LunarInfo) map[string]any {
	if info == nil {
		return map[string]any{}
	}
	return map[string]any{
		"year": info.GetYear(), "month": info.GetMonth(), "day": info.GetDay(),
		"monthName": info.GetMonthName(), "dayName": info.GetDayName(),
		"isLeapMonth": info.GetIsLeapMonth(), "yearGanZhi": info.GetYearGanZhi(),
		"zodiac": info.GetZodiac(), "dayGanZhi": info.GetDayGanZhi(),
	}
}

func apisLunarConvertData(response *apisv1.LunarConvertResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"solar": apisLunarSolarData(result.GetSolar()), "lunar": apisLunarInfoData(result.GetLunar()),
		"solarTerm": result.GetSolarTerm(),
	}, response.GetReceipt())
}

func apisLunarDayData(response *apisv1.LunarDayResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	payload := map[string]any{
		"solar": apisLunarSolarData(result.GetSolar()), "lunar": apisLunarInfoData(result.GetLunar()),
	}
	if result.GetSolarTerm() != "" {
		payload["solarTerm"] = result.GetSolarTerm()
	}
	if len(result.GetLunarFestivals()) > 0 {
		payload["lunarFestivals"] = result.GetLunarFestivals()
	}
	if len(result.GetSolarFestivals()) > 0 {
		payload["solarFestivals"] = result.GetSolarFestivals()
	}
	return apisResultEnvelope(payload, response.GetReceipt())
}

func apisLunarTermsData(response *apisv1.LunarTermsResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	terms := make([]map[string]any, 0, len(result.GetTerms()))
	for _, term := range result.GetTerms() {
		terms = append(terms, map[string]any{"name": term.GetName(), "date": term.GetDate()})
	}
	return apisResultEnvelope(map[string]any{"year": result.GetYear(), "terms": terms}, response.GetReceipt())
}

// ---- 国家/地区 ----

func apisCountryData(country *apisv1.CountryInfo) map[string]any {
	if country == nil {
		return map[string]any{}
	}
	payload := map[string]any{
		"alpha2": country.GetAlpha2(), "alpha3": country.GetAlpha3(), "numeric": country.GetNumeric(),
		"name": country.GetName(), "nameZh": country.GetNameZh(), "native": country.GetNative(),
		"capital": country.GetCapital(), "continent": country.GetContinent(),
		"continentName": country.GetContinentName(), "phoneCode": country.GetPhoneCode(),
		"currencies": apisStringsData(country.GetCurrencies()),
		"languages":  apisStringsData(country.GetLanguages()),
	}
	if len(country.GetAliases()) > 0 {
		payload["aliases"] = country.GetAliases()
	}
	return payload
}

func apisCountryListData(countries []*apisv1.CountryInfo) []map[string]any {
	items := make([]map[string]any, 0, len(countries))
	for _, country := range countries {
		items = append(items, apisCountryData(country))
	}
	return items
}

func apisCountryLookupData(response *apisv1.CountryLookupResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	return apisResultEnvelope(apisCountryData(response.GetResult()), response.GetReceipt())
}

func apisCountrySearchData(response *apisv1.CountrySearchResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"keyword": result.GetKeyword(), "total": result.GetTotal(), "truncated": result.GetTruncated(),
		"countries": apisCountryListData(result.GetCountries()),
	}, response.GetReceipt())
}

func apisCountryListDataResponse(response *apisv1.CountryListResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"continent": result.GetContinent(), "total": result.GetTotal(),
		"countries": apisCountryListData(result.GetCountries()),
	}, response.GetReceipt())
}

// ---- 手机号归属地 ----

func apisPhoneLookupData(response *apisv1.PhoneLookupResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"phoneMasked": result.GetPhoneMasked(), "prefix": result.GetPrefix(),
		"province": result.GetProvince(), "city": result.GetCity(),
		"zipCode": result.GetZipCode(), "areaCode": result.GetAreaCode(),
		"carrier": result.GetCarrier(), "carrierCode": result.GetCarrierCode(),
	}, response.GetReceipt())
}

// ---- 网站可用性与 TLS 检测 ----

func apisSiteTLSData(info *apisv1.SiteTLSInfo) map[string]any {
	if info == nil {
		return nil
	}
	return map[string]any{
		"enabled": info.GetEnabled(), "valid": info.GetValid(), "version": info.GetVersion(),
		"issuer": info.GetIssuer(), "subject": info.GetSubject(),
		"expiresAt": info.GetExpiresAt(), "daysRemaining": info.GetDaysRemaining(),
	}
}

func apisSiteCheckData(response *apisv1.SiteCheckResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	payload := map[string]any{
		"url": result.GetUrl(), "finalUrl": result.GetFinalUrl(), "ok": result.GetOk(),
		"statusCode": result.GetStatusCode(), "statusText": result.GetStatusText(),
		"latencyMs": result.GetLatencyMs(), "redirects": apisStringsData(result.GetRedirects()),
		"contentType": result.GetContentType(), "server": result.GetServer(),
		"contentLength": result.GetContentLength(), "protocol": result.GetProtocol(),
	}
	if result.GetTls() != nil {
		payload["tls"] = apisSiteTLSData(result.GetTls())
	}
	if result.GetError() != "" {
		payload["error"] = result.GetError()
	}
	return apisResultEnvelope(payload, response.GetReceipt())
}

// ---- UA 解析 ----

func apisUAParseData(response *apisv1.UAParseResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	browser := map[string]any{"name": "", "version": ""}
	if result.GetBrowser() != nil {
		browser = map[string]any{"name": result.GetBrowser().GetName(), "version": result.GetBrowser().GetVersion()}
	}
	osInfo := map[string]any{"name": "", "version": ""}
	if result.GetOs() != nil {
		osInfo = map[string]any{"name": result.GetOs().GetName(), "version": result.GetOs().GetVersion()}
	}
	engine := map[string]any{"name": "", "version": ""}
	if result.GetEngine() != nil {
		engine = map[string]any{"name": result.GetEngine().GetName(), "version": result.GetEngine().GetVersion()}
	}
	payload := map[string]any{
		"ua": result.GetUa(), "browser": browser, "os": osInfo, "engine": engine,
		"platform": result.GetPlatform(), "mobile": result.GetMobile(), "bot": result.GetBot(),
		"botName": result.GetBotName(), "model": result.GetModel(), "localization": result.GetLocalization(),
	}
	return apisResultEnvelope(payload, response.GetReceipt())
}

// ---- 三方授权登录 ----

func apisOAuthProvidersData(response *apisv1.OAuthProvidersResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	providers := make([]map[string]any, 0, len(response.GetResult().GetProviders()))
	for _, item := range response.GetResult().GetProviders() {
		providers = append(providers, map[string]any{
			"provider": item.GetProvider(), "name": item.GetName(), "enabled": item.GetEnabled(),
			"configured": item.GetConfigured(), "available": item.GetAvailable(),
			"supportsUnionId": item.GetSupportsUnionId(), "scopes": apisStringsData(item.GetScopes()),
		})
	}
	return apisResultEnvelope(map[string]any{"providers": providers}, response.GetReceipt())
}

func apisOAuthAuthorizeData(response *apisv1.OAuthAuthorizeResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"authorizeUrl": result.GetAuthorizeUrl(), "state": result.GetState(), "expiresAt": result.GetExpiresAt(),
	}, response.GetReceipt())
}

func apisOAuthExchangeData(response *apisv1.OAuthExchangeResponse) map[string]any {
	if response.GetResult() == nil {
		return apisResultEnvelope(nil, response.GetReceipt())
	}
	result := response.GetResult()
	return apisResultEnvelope(map[string]any{
		"provider": result.GetProvider(), "openId": result.GetOpenId(), "unionId": result.GetUnionId(),
		"nickname": result.GetNickname(), "avatarUrl": result.GetAvatarUrl(), "gender": result.GetGender(),
		"province": result.GetProvince(), "city": result.GetCity(),
		"country": result.GetCountry(), "email": result.GetEmail(),
	}, response.GetReceipt())
}

// apisStringsData - repeated string → JSON 数组（空列表返回空数组而非 null，与 HTTP 侧非 nil 空切片同形）。
func apisStringsData(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	return values
}
