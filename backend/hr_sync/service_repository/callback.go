package service_repository

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	general_service "csun_server-backend/general/service_repository"
)

const (
	EventKeyTest          = "event_test"
	EventKeyEmployeeAdd   = "employee_add"
	EventKeyEmployeeLeave = "employee_leave"

	ResultCodeSuccess = "SUCCESS"
	ResultCodeFail    = "FAIL"
	ResultMsgOK       = "OK"
)

type CallbackParams struct {
	Key  string
	Data json.RawMessage
}

type CallbackResult struct {
	ResultCode string `json:"result_code"`
	ResultMsg  string `json:"result_msg"`
}

type CallbackService interface {
	HandleCallback(ctx context.Context, params *CallbackParams) (*CallbackResult, error)
}

type callbackRepository interface{}

type defaultCallbackRepository struct {
	db *general_service.DBEngine
}

type callbackService struct {
	repo callbackRepository
}

func NewCallbackService(db *general_service.DBEngine) CallbackService {
	return &callbackService{
		repo: &defaultCallbackRepository{db: db},
	}
}

func NewMockCallbackService(repo callbackRepository) CallbackService {
	return &callbackService{
		repo: repo,
	}
}

// CallbackParams
//
//	{
//			"key": ""
//			"data": [员工id]
//	}
func (s *callbackService) HandleCallback(ctx context.Context, params *CallbackParams) (*CallbackResult, error) {
	if params == nil || params.Key == "" {
		return nil, errors.New("回调事件 key 不能为空")
	}

	switch params.Key {
	case EventKeyTest:
		log.Printf("[HRSync Callback : HandleCallback] 收到回调事件: key=%s, data=%s", params.Key, string(params.Data))
		return &CallbackResult{
			ResultCode: ResultCodeSuccess,
			ResultMsg:  ResultMsgOK,
		}, nil
	case EventKeyEmployeeAdd:
		log.Printf("[HRSync Callback : HandleCallback] 收到回调事件: key=%s, data=%s", params.Key, string(params.Data))
		asyncCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		go func() {
			defer cancel()
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[HRSync Callback : HandleCallback] 异步处理员工离职 panic: panic=%v", r)
				}
			}()
			if err := s.HandleEmpAdd(asyncCtx, params); err != nil {
				log.Printf("[HRSync Callback : HandleCallback] 异步处理员工离职失败: err=%v", err)
			}
		}()
		return &CallbackResult{ResultCode: ResultCodeSuccess, ResultMsg: ResultMsgOK}, nil
	case EventKeyEmployeeLeave:
		log.Printf("[HRSync Callback : HandleCallback] 收到回调事件: key=%s, data=%s", params.Key, string(params.Data))
		asyncCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		go func() {
			defer cancel()
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[HRSync Callback : HandleCallback] 异步处理员工离职 panic: panic=%v", r)
				}
			}()
			if err := s.HandleEmpLeave(asyncCtx, params); err != nil {
				log.Printf("[HRSync Callback : HandleCallback] 异步处理员工离职失败: err=%v", err)
			}
		}()
		return &CallbackResult{ResultCode: ResultCodeSuccess, ResultMsg: ResultMsgOK}, nil
	default:
		return &CallbackResult{
			ResultCode: ResultCodeSuccess,
			ResultMsg:  ResultMsgOK,
		}, nil
	}
}

// 公共全局变量 统一定义
const (
	// 2号人事
	Hao2BaseURL   = "https://openapi.2haohr.com"
	Hao2CorpID    = "c211f04d-73f5-4a9f-a177-673978c9b893"
	Hao2AppID     = "d9f17108980a47d1b6bdc754b1919044"
	Hao2AppSecret = "c1da0426dcd341e4a17a324c0cf87d7c9f1eacee45e0492ba6b81d333df0e8e6"

	// 企业微信
	QwBaseURL    = "https://qyapi.weixin.qq.com"
	QwCorpID     = "ww1635876265140d51"
	QwCorpSecret = "JVkh-ZhdIVhr9I41odP4qmNwHZbgh-waqLQuSbuxI5I"

	ErpBaseURL        = "http://111.22.74.80:9001/u9c"
	ErpUserCode       = "15202987004"
	ErpEntcode        = "301"
	ErpZhuzhouOrgCode = "101"
	ErpChengduOrgCode = "102"

	ErpClientID     = "APP1"
	ErpClientSecret = "9164cea5b2c248f7b2379722ea03c1b9"

	// 常量字段
	DepNameZhuzhou        = "湖南世鑫新材料有限公司"
	DepNameChengdu        = "世鑫新材料（成都）有限公司"
	ErpZhuzhouWhichOrg    = "Zhuzhou"
	ErpChengduWhichOrg    = "Chengdu"
	ErpOperatorDeptCode   = "DFP"
	ErpOperatorType       = 13
	ErpOperateType        = 0
	ErpEffectiveDate      = "2026.10.01"
	ErpDisableDate        = "9999.12.31"
	ErpNationalityCode    = "142"
	ErpCertificateType    = 0
	ErpPersonCategoryCode = "04"
	ErpPositionPrefix     = "DDGW_"
)

type BatchContext struct {
	http_client *http.Client
	// access_token类
	Hao2AccessToken string
	QwAccessToken   string
}

type EmpContext struct {
	// 系统中
	// 2号人事
	Hao2EmpID    string
	Hao2EmpDepID string
	CurOrgID     string
	// 企业微信
	QwUserID string
	// ERP
	ErpCode     string
	ErpToken    string
	ErpOrgCode  string
	ErpWhichOrg string

	// 个人绝对信息
	EmpName   string
	EmpNum    string
	EmpMobile string
}

// 业务背景：
// 员工新增：有可能一次新增多个
// 员工离职：每次只会操作一个员工离职
func (s *callbackService) HandleEmpAdd(ctx context.Context, params *CallbackParams) error {
	log.Printf("[HRSync Callback : HandleEmpAdd] 进入 HandleEmpAdd")
	// 0. 拿出员工id列表
	var empIDs []string
	if err := json.Unmarshal(params.Data, &empIDs); err != nil || len(empIDs) == 0 {
		return errors.New("回调数据中员工id为空")
	}

	// 1. 构造批次上下文，并获取批次共用的 access_token
	BatchCtx := &BatchContext{
		http_client: CreateHttpClient(),
	}
	if err := GetHao2AccessToken(ctx, BatchCtx, nil); err != nil {
		return err
	}

	// 2. 遍历员工id列表，串行逐个处理
	var errs []error
	for _, empID := range empIDs {
		EmpCtx := &EmpContext{Hao2EmpID: empID}
		if err := s.handleSingleEmpAdd(ctx, BatchCtx, EmpCtx); err != nil {
			log.Printf("[HRSync Callback : HandleEmpAdd] 处理员工失败: empID=%s, err=%v", empID, err)
			errs = append(errs, fmt.Errorf("员工 %s 新增处理失败: %w", empID, err))
		}
	}

	return errors.Join(errs...)
}

func (s *callbackService) handleSingleEmpAdd(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	// 2. 用员工id，查询多项个人信息
	if err := GetHao2EmpInfo(ctx, BatchCtx, EmpCtx); err != nil {
		return err
	}

	// 3. 判断员工在哪个分公司、给ErpOrgCode赋值
	if err := JudgeWhichOrgAndAssign(ctx, BatchCtx, EmpCtx); err != nil {
		return err
	}

	// 不做企微处理

	// 5. “ERP”

	// 5.1 获取授权码
	if err := GetErpAuthorizeCode(ctx, BatchCtx, EmpCtx); err != nil {
		return err
	}

	// 5.2 获取Token
	if err := GetErpToken(ctx, BatchCtx, EmpCtx); err != nil {
		return err
	}

	// 5.3 创建联系对象 CreateErpContact
	if err := CreateErpContact(ctx, BatchCtx, EmpCtx); err != nil {
		return err
	}

	// 5.4 创建用户 CreateErpUser
	if err := CreateErpUser(ctx, BatchCtx, EmpCtx); err != nil {
		return err
	}

	// 5.5 创建业务员 CreateOperator
	if err := CreateOperator(ctx, BatchCtx, EmpCtx); err != nil {
		return err
	}

	// 5.6 创建人员信息 CreatePersonInfoDoc
	if err := CreatePersonInfoDoc(ctx, BatchCtx, EmpCtx); err != nil {
		return err
	}

	return nil
}

func (s *callbackService) HandleEmpLeave(ctx context.Context, params *CallbackParams) error {
	log.Printf("[HRSync Callback : HandleEmpLeave] 进入 HandleEmpLeave")
	// 0. 拿出CallbackParams中Data字段列表中的员工id列表
	var empIDs []string
	if err := json.Unmarshal(params.Data, &empIDs); err != nil || len(empIDs) == 0 {
		return errors.New("回调数据中员工id为空")
	}

	// 1. 构造批次上下文，并获取批次共用的 access_token
	BatchCtx := &BatchContext{
		http_client: CreateHttpClient(),
	}
	if err := GetHao2AccessToken(ctx, BatchCtx, nil); err != nil {
		return err
	}
	if err := GetQwAccessToken(ctx, BatchCtx, nil); err != nil {
		return err
	}

	// 2. 遍历员工id列表，串行逐个处理
	var errs []error
	for _, empID := range empIDs {
		EmpCtx := &EmpContext{Hao2EmpID: empID}
		if err := s.handleSingleEmpLeave(ctx, BatchCtx, EmpCtx); err != nil {
			log.Printf("[HRSync Callback : HandleEmpLeave] 处理员工失败: empID=%s, err=%v", empID, err)
			errs = append(errs, fmt.Errorf("员工 %s 离职处理失败: %w", empID, err))
		}
	}

	return errors.Join(errs...)
}

func (s *callbackService) handleSingleEmpLeave(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	// 2. 用员工id，查询多项个人信息
	// 调用哪个接口：获取员工信息
	// 拿到姓名、工号、手机号，分别定义并赋给.http同名变量
	if err := GetHao2EmpInfo(ctx, BatchCtx, EmpCtx); err != nil {
		return err
	}

	// 3. 判断员工在哪个分公司、完成ErpOrgCode的赋值——封装为一个函数
	if err := JudgeWhichOrgAndAssign(ctx, BatchCtx, EmpCtx); err != nil {
		return err
	}

	var wg sync.WaitGroup
	var qwErr, erpErr error

	// 4. 两路并发的第一路“企业微信”
	wg.Add(1)
	go func() {
		defer wg.Done()

		// 4.2 手机号换userid
		if qwErr = GetQwUserIDByMobile(ctx, BatchCtx, EmpCtx); qwErr != nil {
			return
		}

		// 4.3 更新成员（禁用）
		qwErr = DisableQwMember(ctx, BatchCtx, EmpCtx)
	}()

	// 5. 两路并发的第二路“ERP”
	wg.Add(1)
	go func() {
		defer wg.Done()

		// 5.1 获取授权码
		if erpErr = GetErpAuthorizeCode(ctx, BatchCtx, EmpCtx); erpErr != nil {
			return
		}

		// 5.2 获取Token：
		if erpErr = GetErpToken(ctx, BatchCtx, EmpCtx); erpErr != nil {
			return
		}

		// 倒序删除：人员信息、业务员、用户、联系对象
		// 无法删除：人员信息、联系对象
		// 人员信息（删除没接口，只能修改）：无法实现，因为数据表ID必填
		// 联系对象：被人员信息引用

		// 删除业务员：成功则跳过失效业务员，失败则记录错误并执行失效业务员
		if err := DeleteOperator(ctx, BatchCtx, EmpCtx); err != nil {
			erpErr = errors.Join(erpErr, err)
			// 失效业务员
			if err := DisableOperator(ctx, BatchCtx, EmpCtx); err != nil {
				erpErr = errors.Join(erpErr, err)
			}
		}

		// 删除用户：成功则跳过失效用户，失败则记录错误并执行失效用户
		if err := DeleteErpUser(ctx, BatchCtx, EmpCtx); err != nil {
			erpErr = errors.Join(erpErr, err)
			// 失效用户
			if err := DisableErpUser(ctx, BatchCtx, EmpCtx); err != nil {
				erpErr = errors.Join(erpErr, err)
			}
		}
	}()

	wg.Wait()
	if err := errors.Join(qwErr, erpErr); err != nil {
		return err
	}

	return nil
}

// 创建http Client
func CreateHttpClient() *http.Client {
	log.Printf("[HRSync Callback : CreateHttpClient] 进入 CreateHttpClient")
	return &http.Client{Timeout: 10 * time.Minute}
}

func GetHao2AccessToken(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : GetHao2AccessToken] 进入 GetHao2AccessToken")
	body, _ := json.Marshal(map[string]string{"corp_id": Hao2CorpID, "app_id": Hao2AppID, "app_secret": Hao2AppSecret})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, Hao2BaseURL+"/api/home/get_token/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var res struct {
		Data struct {
			AccessToken string `json:"access_token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return err
	}
	BatchCtx.Hao2AccessToken = res.Data.AccessToken
	return nil
}

func GetHao2EmpInfo(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : GetHao2EmpInfo] 进入 GetHao2EmpInfo, Hao2EmpID=%s", EmpCtx.Hao2EmpID)
	u := Hao2BaseURL + "/api/employees/" + EmpCtx.Hao2EmpID + "/?access_token=" + url.QueryEscape(BatchCtx.Hao2AccessToken)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("获取2号人事员工信息失败: status=%d, body=%s", resp.StatusCode, string(raw))
	}

	var res struct {
		Errcode int    `json:"errcode"`
		Errmsg  string `json:"errmsg"`
		Data    struct {
			Name         string `json:"name"`
			EmpNo        string `json:"emp_no"`
			Mobile       string `json:"mobile"`
			DepartmentID string `json:"department_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return fmt.Errorf("解析2号人事员工信息失败: %w, body=%s", err, string(raw))
	}

	if err := json.Unmarshal(raw, &res); err != nil {
		return err
	}
	EmpCtx.EmpName, EmpCtx.EmpNum, EmpCtx.EmpMobile, EmpCtx.Hao2EmpDepID = res.Data.Name, res.Data.EmpNo, res.Data.Mobile, res.Data.DepartmentID
	log.Printf("[HRSync Callback : GetHao2EmpInfo] 获取2号人事员工信息成功: EmpName=%s, EmpNum=%s, EmpMobile=%s, Hao2EmpDepID=%s", EmpCtx.EmpName, EmpCtx.EmpNum, EmpCtx.EmpMobile, EmpCtx.Hao2EmpDepID)
	if EmpCtx.EmpMobile == "" || EmpCtx.Hao2EmpDepID == "" {
		return fmt.Errorf("2号人事员工关键信息为空: mobile=%q, department_id=%q, body=%s", EmpCtx.EmpMobile, EmpCtx.Hao2EmpDepID, string(raw))
	}
	return nil
}

// 定义函数JudgeWhichOrgAndAssign
func JudgeWhichOrgAndAssign(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : JudgeWhichOrgAndAssign] 进入 JudgeWhichOrgAndAssign, Hao2EmpDepID=%s", EmpCtx.Hao2EmpDepID)
	if EmpCtx.Hao2EmpDepID == "" {
		return errors.New("员工部门ID为空，无法判断所属分公司")
	}
	// 3.1 用株洲公司名查询它的“组织ID”，赋给CurOrgID
	// 调用哪个接口：查找组织
	u1 := Hao2BaseURL + "/api/departments/search_dept/?access_token=" + url.QueryEscape(BatchCtx.Hao2AccessToken) + "&keyword=" + url.QueryEscape(DepNameZhuzhou)
	req1, _ := http.NewRequestWithContext(ctx, http.MethodGet, u1, nil)
	resp1, err := BatchCtx.http_client.Do(req1)
	if err != nil {
		return err
	}
	defer resp1.Body.Close()

	var res struct {
		Data struct {
			Objects []struct {
				ID string `json:"id"`
			} `json:"objects"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp1.Body).Decode(&res); err != nil {
		return err
	}
	if len(res.Data.Objects) == 0 {
		return errors.New("未找到株洲公司组织ID")
	}
	EmpCtx.CurOrgID = res.Data.Objects[0].ID

	// 3.2 用组织ID查
	// 调用哪个接口：获取组织列表
	u2 := Hao2BaseURL + "/api/departments/?access_token=" + url.QueryEscape(BatchCtx.Hao2AccessToken) + "&id=" + url.QueryEscape(EmpCtx.CurOrgID)
	req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, u2, nil)
	resp2, err := BatchCtx.http_client.Do(req2)
	if err != nil {
		return err
	}
	defer resp2.Body.Close()

	// 拿到整个response拍平为字符串
	// 做字符串匹配，决定给ErpOrgCode赋哪个值
	// ErpOrgCode = Hao2EmpDepID in resp ? ErpZhuzhouOrgCode : ErpChengduOrgCode
	raw, err := io.ReadAll(resp2.Body)
	if err != nil {
		return err
	}
	EmpCtx.ErpOrgCode, EmpCtx.ErpWhichOrg = ErpChengduOrgCode, ErpChengduWhichOrg
	if strings.Contains(string(raw), EmpCtx.Hao2EmpDepID) {
		EmpCtx.ErpOrgCode, EmpCtx.ErpWhichOrg = ErpZhuzhouOrgCode, ErpZhuzhouWhichOrg
	}
	return nil
}

func GetQwAccessToken(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : GetQwAccessToken] 进入 GetQwAccessToken")
	// 构造并发送获取企微 AccessToken 请求
	u := QwBaseURL + "/cgi-bin/gettoken?corpid=" + url.QueryEscape(QwCorpID) + "&corpsecret=" + url.QueryEscape(QwCorpSecret)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析响应并保存 QwAccessToken
	var res struct {
		Errcode     int    `json:"errcode"`
		Errmsg      string `json:"errmsg"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return err
	}

	if res.Errcode != 0 {
		return errors.New(res.Errmsg)
	}
	BatchCtx.QwAccessToken = res.AccessToken
	return nil
}

func GetQwUserIDByMobile(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : GetQwUserIDByMobile] 进入 GetQwUserIDByMobile, EmpMobile=%s", EmpCtx.EmpMobile)
	// 构造并发送手机号换 userid 请求
	u := QwBaseURL + "/cgi-bin/user/getuserid?access_token=" + url.QueryEscape(BatchCtx.QwAccessToken)
	body, _ := json.Marshal(map[string]string{"mobile": EmpCtx.EmpMobile})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析响应中的 userid
	var res struct {
		Errcode int    `json:"errcode"`
		Errmsg  string `json:"errmsg"`
		UserID  string `json:"userid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return err
	}

	// 校验业务状态码并赋值 QwUserID
	if res.Errcode != 0 {
		return errors.New(res.Errmsg)
	}
	EmpCtx.QwUserID = res.UserID
	return nil
}

func GetErpAuthorizeCode(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : GetErpAuthorizeCode] 进入 GetErpAuthorizeCode")
	// 构造并发送获取 ERP 授权码请求
	u := ErpBaseURL + "/webapi/OAuth2/GetAuthorizeCode?clientid=" + url.QueryEscape(ErpClientID) + "&clientsecret=" + url.QueryEscape(ErpClientSecret)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析响应并保存 ErpCode
	var res struct {
		Data string `json:"Data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return err
	}
	EmpCtx.ErpCode = res.Data
	return nil
}

func GetErpToken(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : GetErpToken] 进入 GetErpToken, ErpOrgCode=%s", EmpCtx.ErpOrgCode)
	// 构造并发送 ERP 登录获取 Token 请求
	q := url.Values{"userCode": {ErpUserCode}, "entcode": {ErpEntcode}, "orgcode": {EmpCtx.ErpOrgCode}, "code": {EmpCtx.ErpCode}}
	u := ErpBaseURL + "/webapi/OAuth2/Login?" + q.Encode()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析响应并保存 ErpToken
	var res struct {
		Data string `json:"Data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return err
	}
	EmpCtx.ErpToken = res.Data
	return nil
}

func CreateErpContact(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : CreateErpContact] 进入 CreateErpContact, EmpNum=%s, EmpName=%s", EmpCtx.EmpNum, EmpCtx.EmpName)
	// 拆分员工姓名（姓取首字，名取其余字符）
	runes := []rune(EmpCtx.EmpName)
	var lastName, firstName string
	if len(runes) > 0 {
		lastName, firstName = string(runes[:1]), string(runes[1:])
	}

	// 构造联系对象请求体（U9C 接口要求数组格式）
	payload := []map[string]any{{
		"OtherID":           EmpCtx.Hao2EmpID,
		"Code":              EmpCtx.EmpNum,
		"Name":              EmpCtx.EmpName,
		"ContactType":       0,
		"IsEmailNotify":     true,
		"IsMessageNotify":   true,
		"IsEmployeeContact": true,
		"PersonName": map[string]string{
			"DisplayName": EmpCtx.EmpName,
			"LastName":    lastName,
			"FirstName":   firstName},
		"Mobils": []map[string]any{{
			"MobilNum":  EmpCtx.EmpMobile,
			"Usage":     1,
			"IsDefault": true}},
	}}
	body, _ := json.Marshal(payload)

	// 发送创建联系对象 POST 请求
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ErpBaseURL+"/webapi/Contact/Create", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("token", EmpCtx.ErpToken)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析并校验 U9C 返回结果
	if err := checkErpCreateResult(resp.Body); err != nil {
		return err
	}
	log.Printf("[HRSync Callback : CreateErpContact] 创建%s的ERP联系对象成功！", EmpCtx.EmpName)
	return nil
}

func CreateErpUser(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : CreateErpUser] 进入 CreateErpUser, EmpMobile=%s, EmpName=%s", EmpCtx.EmpMobile, EmpCtx.EmpName)
	// 构造用户请求体（U9C 接口要求数组格式）
	payload := []map[string]any{{
		"Code": EmpCtx.EmpMobile, "Name": EmpCtx.EmpName, "DisplayName": EmpCtx.EmpName,
		"LoginLanguage": map[string]string{"Code": "zh-CN"},
		"Contact":       map[string]string{"Code": EmpCtx.EmpNum},
		"IsAlive":       true,
		"Effective": map[string]string{
			"IsEffective":   "true",
			"EffectiveDate": time.Now().Format("2006.01.02"),
			"DisableDate":   ErpDisableDate},
	}}
	body, _ := json.Marshal(payload)

	// 发送创建用户 POST 请求
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ErpBaseURL+"/webapi/UserInfo/Create", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("token", EmpCtx.ErpToken)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析并校验 U9C 返回结果
	if err := checkErpCreateResult(resp.Body); err != nil {
		return err
	}
	log.Printf("[HRSync Callback : CreateErpUser] 创建%s的ERP用户成功！", EmpCtx.EmpName)
	return nil
}

func CreateOperator(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : CreateOperator] 进入 CreateOperator, EmpNum=%s, EmpName=%s", EmpCtx.EmpNum, EmpCtx.EmpName)
	// 构造业务员请求体（U9C 接口要求数组格式）
	payload := []map[string]any{{
		"Org_Code":  "",
		"Dept_Code": ErpOperatorDeptCode,
		"Code":      EmpCtx.EmpNum,
		"Name":      EmpCtx.EmpName,
		"OperatorLine": []map[string]int{{
			"OperatorType": ErpOperatorType,
			"OperateType":  ErpOperateType}},
		"Contact_Code":            EmpCtx.EmpNum,
		"Effective_IsEffective":   true,
		"Effective_EffectiveDate": time.Now().Format("2006.01.02"),
		"Effective_DisableDate":   ErpDisableDate,
		"OtherID":                 EmpCtx.Hao2EmpID,
	}}
	body, _ := json.Marshal(payload)

	// 发送创建业务员 POST 请求
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ErpBaseURL+"/webapi/Operator/Create", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("token", EmpCtx.ErpToken)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析并校验 U9C 返回结果
	if err := checkErpCreateResult(resp.Body); err != nil {
		return err
	}
	log.Printf("[HRSync Callback : CreateOperator] 创建%s的ERP业务员成功！", EmpCtx.EmpName)
	return nil
}

func CreatePersonInfoDoc(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : CreatePersonInfoDoc] 进入 CreatePersonInfoDoc, EmpNum=%s, EmpName=%s", EmpCtx.EmpNum, EmpCtx.EmpName)
	// 构造人员信息请求体（对象格式）
	today, posCode := time.Now().Format("2006.01.02"), ErpPositionPrefix+EmpCtx.ErpWhichOrg
	payload := map[string]any{
		"ContactCode":     EmpCtx.EmpNum,
		"NationalityCode": ErpNationalityCode,
		"CertificateType": ErpCertificateType,
		"PersonID":        EmpCtx.EmpMobile,
		"Name":            EmpCtx.EmpName,
		"OccupationDate":  today,
		"EmployeeArchives": []map[string]any{{
			"WorkingOrgCode":     EmpCtx.ErpOrgCode,
			"PersonCategoryCode": ErpPersonCategoryCode,
			"EmployeeCode":       EmpCtx.EmpNum,
			"EntranceDate":       today,
			"BusinessOrgCode":    EmpCtx.ErpOrgCode,
			"PositionCode":       posCode}},
		"EmployeeAssignments": []map[string]any{{
			"BusinessOrgCode": EmpCtx.ErpOrgCode,
			"PositionCode":    posCode,
			"AssgnBeginDate":  today}},
	}
	body, _ := json.Marshal(payload)

	// 发送创建人员信息 POST 请求
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ErpBaseURL+"/webapi/PersonInfoDoc/CreatePersonInfo", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("token", EmpCtx.ErpToken)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析 U9C 返回结果
	var res struct {
		ResCode   int    `json:"ResCode"`
		Success   bool   `json:"Success"`
		ResMsg    string `json:"ResMsg"`
		Exception string `json:"Exception"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return err
	}

	// 校验接口执行状态
	if res.ResCode != 0 || !res.Success {
		if msg := strings.TrimSpace(res.ResMsg + " " + res.Exception); msg != "" {
			return errors.New(msg)
		}
		return errors.New("ERP 接口返回失败")
	}
	log.Printf("[HRSync Callback : CreatePersonInfoDoc] 创建%s的ERP人员信息成功！", EmpCtx.EmpName)
	return nil
}

func DisableQwMember(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : DisableQwMember] 进入 DisableQwMember, QwUserID=%s", EmpCtx.QwUserID)
	// 构造并发送更新成员（禁用）请求
	u := QwBaseURL + "/cgi-bin/user/update?access_token=" + url.QueryEscape(BatchCtx.QwAccessToken)
	body, _ := json.Marshal(map[string]any{
		"userid": EmpCtx.QwUserID,
		"enable": 0})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析并校验企微返回结果
	var res struct {
		Errcode int    `json:"errcode"`
		Errmsg  string `json:"errmsg"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return err
	}

	if res.Errcode != 0 {
		return errors.New(res.Errmsg)
	}
	log.Printf("[HRSync Callback : DisableQwMember] 禁用%s的企微成员成功！", EmpCtx.EmpName)
	return nil
}

func DeleteOperator(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : DeleteOperator] 进入 DeleteOperator, EmpNum=%s, ErpOrgCode=%s", EmpCtx.EmpNum, EmpCtx.ErpOrgCode)
	// 构造删除业务员请求体（U9C 接口要求数组格式）
	payload := []map[string]string{{
		"Code":     EmpCtx.EmpNum,
		"Org_Code": EmpCtx.ErpOrgCode,
		"OtherID":  EmpCtx.Hao2EmpID,
	}}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	// 发送删除业务员 POST 请求
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ErpBaseURL+"/webapi/Operator/Delete", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("token", EmpCtx.ErpToken)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析并校验 U9C 返回结果
	if err := checkErpCreateResult(resp.Body); err != nil {
		return err
	}
	log.Printf("[HRSync Callback : DeleteOperator] 删除%s的ERP业务员成功！", EmpCtx.EmpName)
	return nil
}

func DisableOperator(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : DisableOperator] 进入 DisableOperator, EmpNum=%s, ErpOrgCode=%s", EmpCtx.EmpNum, EmpCtx.ErpOrgCode)
	// 构造失效业务员请求体（U9C 接口要求数组格式）
	payload := []map[string]any{{
		"Org_Code":                EmpCtx.ErpOrgCode,
		"Dept_Code":               ErpOperatorDeptCode,
		"Code":                    EmpCtx.EmpNum,
		"Name":                    EmpCtx.EmpName,
		"OtherID":                 EmpCtx.Hao2EmpID,
		"OperatorLine":            []map[string]int{{"ID": 0, "OperateType": 2, "OperatorType": ErpOperatorType}},
		"Effective_IsEffective":   false,
		"Effective_EffectiveDate": ErpEffectiveDate,
		"Effective_DisableDate":   time.Now().Format("2006.01.02"),
	}}
	// 序列化请求体
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	// 构造修改业务员 POST 请求
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ErpBaseURL+"/webapi/Operator/Modify", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("token", EmpCtx.ErpToken)

	// 发送请求并确保关闭响应体
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析并校验 U9C 返回结果
	if err := checkErpCreateResult(resp.Body); err != nil {
		return err
	}
	log.Printf("[HRSync Callback : DisableOperator] 失效%s的ERP业务员成功！", EmpCtx.EmpName)
	return nil
}

func DeleteErpUser(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : DeleteErpUser] 进入 DeleteErpUser, EmpMobile=%s", EmpCtx.EmpMobile)
	// 构造删除用户请求体（U9C 接口要求数组格式）
	payload := []map[string]string{{
		"Code": EmpCtx.EmpMobile,
	}}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	// 发送删除用户 POST 请求
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ErpBaseURL+"/webapi/UserInfo/Delete", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("token", EmpCtx.ErpToken)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析并校验 U9C 返回结果
	if err := checkErpCreateResult(resp.Body); err != nil {
		return err
	}
	log.Printf("[HRSync Callback : DeleteErpUser] 删除%s的ERP用户成功！", EmpCtx.EmpName)
	return nil
}

func DisableErpUser(ctx context.Context, BatchCtx *BatchContext, EmpCtx *EmpContext) error {
	log.Printf("[HRSync Callback : DisableErpUser] 进入 DisableErpUser, EmpMobile=%s", EmpCtx.EmpMobile)
	// 构造失效用户请求体（U9C 接口要求数组格式）
	payload := []map[string]any{{
		"Code":    EmpCtx.EmpMobile,
		"Name":    EmpCtx.EmpName,
		"IsAlive": false,
		"Effective": map[string]string{
			"IsEffective":   "false",
			"EffectiveDate": ErpEffectiveDate,
			"DisableDate":   time.Now().Format("2006.01.02"),
		},
	}}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	// 发送修改用户 POST 请求
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ErpBaseURL+"/webapi/UserInfo/Modify", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("token", EmpCtx.ErpToken)
	resp, err := BatchCtx.http_client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// 解析并校验 U9C 返回结果
	if err := checkErpCreateResult(resp.Body); err != nil {
		return err
	}
	log.Printf("[HRSync Callback : DisableErpUser] 失效%s的ERP用户成功！", EmpCtx.EmpName)
	return nil
}

func checkErpCreateResult(r io.Reader) error {
	// 解析 U9C 公共响应与明细结果
	var res struct {
		ResCode   int    `json:"ResCode"`
		Success   bool   `json:"Success"`
		ResMsg    string `json:"ResMsg"`
		Exception string `json:"Exception"`
		Data      []struct {
			IsSucess bool   `json:"IsSucess"`
			ErrorMsg string `json:"ErrorMsg"`
		} `json:"Data"`
	}
	if err := json.NewDecoder(r).Decode(&res); err != nil {
		return err
	}

	// 校验接口级与数据级执行状态
	if res.ResCode != 0 || !res.Success {
		if msg := strings.TrimSpace(res.ResMsg + " " + res.Exception); msg != "" {
			return errors.New(msg)
		}
		return errors.New("ERP 接口返回失败")
	}
	if len(res.Data) > 0 && !res.Data[0].IsSucess {
		return errors.New(res.Data[0].ErrorMsg)
	}
	return nil
}
