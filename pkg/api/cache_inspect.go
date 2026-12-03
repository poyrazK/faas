package api

import (
	"errors"
	"net/url"
	"strings"
)

const CacheInspectControlSuffix = "/cache-inspect"

type CacheInspectRequest struct {
	Host string `json:"host,omitempty"`
	Path string `json:"path"`
}

type CacheInspectResult struct {
	ContentVersion  string `json:"content_version,omitempty"`
	State           string `json:"state"`
	Tier            string `json:"tier,omitempty"`
	Reason          string `json:"reason,omitempty"`
	AgeSeconds      *int64 `json:"age_seconds,omitempty"`
	FreshForSeconds *int64 `json:"fresh_for_seconds,omitempty"`
}

type CacheInspectControlRequest struct {
	CacheInspectRequest
	AppID  string `json:"app_id"`
	RuleID string `json:"rule_id"`
}

type CacheInspectControlResponse struct {
	AppID  string             `json:"app_id"`
	RuleID string             `json:"rule_id"`
	Result CacheInspectResult `json:"result"`
}

// ParseCacheCheckPath preserves escapes, query ordering, and an empty query.
func ParseCacheCheckPath(path, method string) (*url.URL, error) {
	if len(path) > 4096 || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "#\\") {
		return nil, errors.New("invalid cache check path")
	}
	target, err := url.ParseRequestURI(path)
	if err != nil || target.IsAbs() || target.Host != "" || EdgeRuleMethodOverride(method, nil, target.RawQuery) != "" {
		return nil, errors.New("invalid cache check path")
	}
	return target, nil
}
