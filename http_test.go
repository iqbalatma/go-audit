package audit

import (
	"net/http"
	"testing"
)

func TestClientIPIgnoresSpoofableHeaders(t *testing.T) {
	r := &http.Request{Header: http.Header{
		"X-Forwarded-For": []string{"1.2.3.4, 5.6.7.8"},
		"X-Real-Ip":       []string{"1.2.3.4"},
	}, RemoteAddr: "9.9.9.9:1234"}
	if ip := clientIP(r); ip != "9.9.9.9" {
		t.Fatalf("clientIP = %q, want the peer 9.9.9.9 — headers are client-controlled", ip)
	}
}

func TestClientIPRemoteAddrWithoutPort(t *testing.T) {
	r := &http.Request{Header: http.Header{}, RemoteAddr: "9.9.9.9"}
	if ip := clientIP(r); ip != "9.9.9.9" {
		t.Fatalf("clientIP = %q, want 9.9.9.9", ip)
	}
}
