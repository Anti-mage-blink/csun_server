package service_repository

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type mockCallbackRepository struct{}

func TestCallbackService_HandleCallback(t *testing.T) {
	ctx := context.Background()
	svc := NewMockCallbackService(&mockCallbackRepository{})

	t.Run("event_test returns SUCCESS and OK", func(t *testing.T) {
		res, err := svc.HandleCallback(ctx, &CallbackParams{
			Key:  "event_test",
			Data: json.RawMessage(`[]`),
		})
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
		if res == nil {
			t.Fatal("expected non-nil result")
		}
		if res.ResultCode != "SUCCESS" || res.ResultMsg != "OK" {
			t.Errorf("expected {SUCCESS, OK}, got {%s, %s}", res.ResultCode, res.ResultMsg)
		}
	})

	t.Run("other event key returns SUCCESS and OK", func(t *testing.T) {
		res, err := svc.HandleCallback(ctx, &CallbackParams{
			Key:  "employee_add",
			Data: json.RawMessage(`["emp-id-1","emp-id-2"]`),
		})
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
		if res.ResultCode != "SUCCESS" || res.ResultMsg != "OK" {
			t.Errorf("expected {SUCCESS, OK}, got {%s, %s}", res.ResultCode, res.ResultMsg)
		}
	})

	t.Run("nil params or empty key returns error", func(t *testing.T) {
		if _, err := svc.HandleCallback(ctx, nil); err == nil {
			t.Error("expected error for nil params, got nil")
		}
		if _, err := svc.HandleCallback(ctx, &CallbackParams{Key: ""}); err == nil {
			t.Error("expected error for empty key, got nil")
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCreateErpContactAndUser(t *testing.T) {
	origEmpID, origNum, origName, origMobile, origToken := Hao2EmpID, EmpNum, EmpName, EmpMobile, ErpToken
	t.Cleanup(func() {
		Hao2EmpID, EmpNum, EmpName, EmpMobile, ErpToken = origEmpID, origNum, origName, origMobile, origToken
	})
	Hao2EmpID, EmpNum, EmpName, EmpMobile, ErpToken = "emp-1", "E001", "欧阳修", "13800138000", "tok-123"

	t.Run("CreateErpContact sends expected payload and headers", func(t *testing.T) {
		var gotReq *http.Request
		var gotBody []map[string]any
		client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			gotReq = req
			raw, _ := io.ReadAll(req.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ResCode":0,"Success":true,"Data":[{"IsSucess":true}]}`))}, nil
		})}
		if err := CreateErpContact(context.Background(), client); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotReq.Method != http.MethodPost || !strings.HasSuffix(gotReq.URL.Path, "/webapi/Contact/Create") {
			t.Fatalf("unexpected request: %s %s", gotReq.Method, gotReq.URL.String())
		}
		if gotReq.Header.Get("token") != "tok-123" || len(gotBody) != 1 {
			t.Fatalf("unexpected token or body len: token=%s len=%d", gotReq.Header.Get("token"), len(gotBody))
		}
		pn := gotBody[0]["PersonName"].(map[string]any)
		mobils := gotBody[0]["Mobils"].([]any)
		if gotBody[0]["OtherID"] != "emp-1" || gotBody[0]["Code"] != "E001" || pn["LastName"] != "欧" || pn["FirstName"] != "阳修" || len(mobils) != 1 {
			t.Fatalf("unexpected contact payload: %+v", gotBody[0])
		}
	})

	t.Run("CreateErpUser sends expected payload and validates failure", func(t *testing.T) {
		var gotBody []map[string]any
		client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(req.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ResCode":0,"Success":true,"Data":[{"IsSucess":true}]}`))}, nil
		})}
		if err := CreateErpUser(context.Background(), client); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		eff := gotBody[0]["Effective"].(map[string]any)
		if gotBody[0]["Code"] != "13800138000" || eff["IsEffective"] != "true" || eff["EffectiveDate"] != time.Now().Format("2006.01.02") {
			t.Fatalf("unexpected user payload: %+v", gotBody[0])
		}

		failClient := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ResCode":0,"Success":true,"Data":[{"IsSucess":false,"ErrorMsg":"编码重复"}]}`))}, nil
		})}
		if err := CreateErpUser(context.Background(), failClient); err == nil || !strings.Contains(err.Error(), "编码重复") {
			t.Fatalf("expected ErrorMsg failure, got: %v", err)
		}
	})
}
