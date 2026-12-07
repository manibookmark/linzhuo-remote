package main

import (
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"lanremote/internal/pairing"
)

func TestNearbyPhoneGrant(t *testing.T) {
	owner, _, err := pairing.New(netip.MustParseAddrPort("192.168.4.10:44888"))
	if err != nil {
		t.Fatal(err)
	}
	h := &fixture{invite: owner}
	request := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/request", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		h.request(out, req)
		return out
	}
	if request(`{"name":""}`).Code != 400 {
		t.Fatal("empty device name accepted")
	}
	get := func() pairing.Invite {
		out := request(`{"name":"测试手机"}`)
		var result struct {
			Invite string `json:"invite"`
		}
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &result) != nil {
			t.Fatal("expected an invitation")
		}
		invite, err := pairing.Parse(result.Invite)
		if err != nil || invite.Fingerprint != owner.Fingerprint || invite.Address != owner.Address || invite.Token == owner.Token {
			t.Fatal("request failed to issue a new scoped invitation")
		}
		return invite
	}
	first, second := get(), get()
	if h.allowed(first.Token) || !h.allowed(second.Token) || !h.allowed(owner.Token) {
		t.Fatal("grant rotation")
	}
	h.grantExpires = time.Now()
	if h.allowed(second.Token) || h.allowed("") {
		t.Fatal("expired grant accepted")
	}
}
