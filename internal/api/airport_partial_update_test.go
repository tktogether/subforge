package api

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

func TestAirportPartialUpdate(t *testing.T) {
	ts, mgr := uiSubServer(t)
	ctx := context.Background()
	subURL := fixtureURL(t)
	subURL2 := subURL + "?v=2"

	node1, err := mgr.AddSelfNode(ctx, "socks5://user:pass@127.0.0.1:1080", "节点1", true, 0)
	if err != nil {
		t.Fatalf("AddSelfNode node1: %v", err)
	}
	node2, err := mgr.AddSelfNode(ctx, "socks5://user:pass@127.0.0.1:1081", "节点2", true, 0)
	if err != nil {
		t.Fatalf("AddSelfNode node2: %v", err)
	}

	type airportResp struct {
		Airport struct {
			ID              int64  `json:"id"`
			Name            string `json:"name"`
			SubscriptionURL string `json:"subscription_url"`
			Remarks         string `json:"remarks"`
			Enabled         bool   `json:"enabled"`
			Pipeline        string `json:"pipeline"`
			FailurePolicy   string `json:"failure_policy"`
			OutboundNode    string `json:"outbound_node"`
		} `json:"airport"`
	}

	const initialPipeline = `[{"op":"dedup"}]`
	st, _, body := uiPostJSON(t, ts, "/api/airports", fmt.Sprintf(
		`{"name":"主机场","subscription_url":%q,"remarks":"初始备注","enabled":true,"pipeline":%q,"failure_policy":"error","outbound_node":%q}`,
		subURL, initialPipeline, fmt.Sprint(node1.ID)))
	if st != http.StatusCreated {
		t.Fatalf("创建机场状态 = %d，body=%s", st, body)
	}
	var created airportResp
	mustJSON(t, body, &created)
	path := fmt.Sprintf("/api/airports/%d", created.Airport.ID)

	t.Run("only enabled false preserves all other fields", func(t *testing.T) {
		st, _, body := uiDoJSON(t, ts, http.MethodPut, path, `{"enabled":false}`)
		if st != http.StatusOK {
			t.Fatalf("status = %d, body = %s", st, body)
		}
		var got airportResp
		mustJSON(t, body, &got)
		a := got.Airport
		if a.Enabled {
			t.Errorf("enabled = true, want false")
		}
		if a.Name != "主机场" {
			t.Errorf("name = %q, want %q", a.Name, "主机场")
		}
		if a.SubscriptionURL != subURL {
			t.Errorf("subscription_url = %q, want %q", a.SubscriptionURL, subURL)
		}
		if a.Remarks != "初始备注" {
			t.Errorf("remarks = %q, want %q", a.Remarks, "初始备注")
		}
		if a.Pipeline != initialPipeline {
			t.Errorf("pipeline = %q, want %q", a.Pipeline, initialPipeline)
		}
		if a.FailurePolicy != "error" {
			t.Errorf("failure_policy = %q, want %q", a.FailurePolicy, "error")
		}
		if a.OutboundNode != fmt.Sprint(node1.ID) {
			t.Errorf("outbound_node = %q, want %q", a.OutboundNode, fmt.Sprint(node1.ID))
		}
	})

	t.Run("only empty pipeline clears pipeline and preserves all other fields", func(t *testing.T) {
		st, _, body := uiDoJSON(t, ts, http.MethodPut, path, `{"pipeline":""}`)
		if st != http.StatusOK {
			t.Fatalf("status = %d, body = %s", st, body)
		}
		var got airportResp
		mustJSON(t, body, &got)
		a := got.Airport
		if a.Pipeline != "" {
			t.Errorf("pipeline = %q, want empty", a.Pipeline)
		}
		if a.Enabled {
			t.Errorf("enabled = true, want false")
		}
		if a.Name != "主机场" {
			t.Errorf("name = %q, want %q", a.Name, "主机场")
		}
		if a.SubscriptionURL != subURL {
			t.Errorf("subscription_url = %q, want %q", a.SubscriptionURL, subURL)
		}
		if a.Remarks != "初始备注" {
			t.Errorf("remarks = %q, want %q", a.Remarks, "初始备注")
		}
		if a.FailurePolicy != "error" {
			t.Errorf("failure_policy = %q, want %q", a.FailurePolicy, "error")
		}
		if a.OutboundNode != fmt.Sprint(node1.ID) {
			t.Errorf("outbound_node = %q, want %q", a.OutboundNode, fmt.Sprint(node1.ID))
		}
	})

	t.Run("only empty name returns 400", func(t *testing.T) {
		st, hdr, body := uiDoJSON(t, ts, http.MethodPut, path, `{"name":""}`)
		if st != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body = %s", st, body)
		}
		uiAssertJSONError(t, "empty name PUT", body, hdr)

		// 校验失败不得修改原记录。
		st, _, body = uiGet(t, ts, path)
		if st != http.StatusOK {
			t.Fatalf("GET status = %d, body = %s", st, body)
		}
		var got airportResp
		mustJSON(t, body, &got)
		if got.Airport.Name != "主机场" {
			t.Errorf("name mutated to %q after 400", got.Airport.Name)
		}
	})

	t.Run("only invalid subscription_url returns 400", func(t *testing.T) {
		st, hdr, body := uiDoJSON(t, ts, http.MethodPut, path, `{"subscription_url":"ftp://invalid.example"}`)
		if st != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body = %s", st, body)
		}
		uiAssertJSONError(t, "invalid subscription_url PUT", body, hdr)
	})

	t.Run("full payload updates all fields", func(t *testing.T) {
		const newPipeline = `[{"op":"sort"}]`
		st, _, body := uiDoJSON(t, ts, http.MethodPut, path, fmt.Sprintf(
			`{"name":"新机场","subscription_url":%q,"remarks":"新备注","enabled":true,"pipeline":%q,"failure_policy":"ignore","outbound_node":%q}`,
			subURL2, newPipeline, fmt.Sprint(node2.ID)))
		if st != http.StatusOK {
			t.Fatalf("status = %d, body = %s", st, body)
		}
		var got airportResp
		mustJSON(t, body, &got)
		a := got.Airport
		if a.Name != "新机场" {
			t.Errorf("name = %q, want %q", a.Name, "新机场")
		}
		if a.SubscriptionURL != subURL2 {
			t.Errorf("subscription_url = %q, want %q", a.SubscriptionURL, subURL2)
		}
		if a.Remarks != "新备注" {
			t.Errorf("remarks = %q, want %q", a.Remarks, "新备注")
		}
		if !a.Enabled {
			t.Errorf("enabled = false, want true")
		}
		if a.Pipeline != newPipeline {
			t.Errorf("pipeline = %q, want %q", a.Pipeline, newPipeline)
		}
		if a.FailurePolicy != "ignore" {
			t.Errorf("failure_policy = %q, want %q", a.FailurePolicy, "ignore")
		}
		if a.OutboundNode != fmt.Sprint(node2.ID) {
			t.Errorf("outbound_node = %q, want %q", a.OutboundNode, fmt.Sprint(node2.ID))
		}
	})

	t.Run("non-existent airport returns 404", func(t *testing.T) {
		st, hdr, body := uiDoJSON(t, ts, http.MethodPut, "/api/airports/999999", `{"enabled":false}`)
		if st != http.StatusNotFound {
			t.Fatalf("status = %d, want 404, body = %s", st, body)
		}
		uiAssertJSONError(t, "missing airport PUT", body, hdr)
	})
}
