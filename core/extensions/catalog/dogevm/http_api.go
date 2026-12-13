// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package dogevm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const HTTPAPIBase = "/api/ext/dogego.dogevm"

// HandleHTTP serves REST under /api/ext/dogego.dogevm/* via host httphandle.
func (s *Service) HandleHTTP(params []json.RawMessage) (interface{}, error) {
	raw := map[string]interface{}{}
	if len(params) > 0 {
		_ = json.Unmarshal(params[0], &raw)
		if len(raw) == 0 {
			var arr []json.RawMessage
			if json.Unmarshal(params[0], &arr) == nil && len(arr) > 0 {
				_ = json.Unmarshal(arr[0], &raw)
			}
		}
	}
	method, _ := raw["method"].(string)
	path, _ := raw["path"].(string)
	method = strings.ToUpper(strings.TrimSpace(method))
	path = strings.Trim(strings.TrimSpace(path), "/")
	query := map[string]string{}
	if q, ok := raw["query"].(map[string]interface{}); ok {
		for k, v := range q {
			query[k] = fmt.Sprint(v)
		}
	}

	jsonOK := func(v interface{}) map[string]interface{} {
		return map[string]interface{}{"status": 200, "json": v, "public": true}
	}
	jsonErr := func(status int, msg string) map[string]interface{} {
		return map[string]interface{}{"status": status, "json": map[string]string{"error": msg}}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	switch {
	case method == "GET" && (path == "" || path == "v1"):
		return jsonOK(s.apiManifest()), nil
	case method == "GET" && path == "v1/status":
		st, err := s.refreshStatus(ctx)
		if err != nil {
			return jsonErr(502, err.Error()), nil
		}
		return jsonOK(st), nil
	case method == "GET" && path == "v1/info":
		info, err := s.ensureInfo(ctx)
		if err != nil {
			return jsonErr(502, err.Error()), nil
		}
		return jsonOK(info), nil
	case method == "GET" && path == "v1/makepaymenturi":
		scheme := query["scheme"]
		if scheme == "" {
			scheme = SchemeDogecoinVM
		}
		uri, err := MakePaymentURI(scheme, query["address"], query["amount"], query["label"], query["message"])
		if err != nil {
			return jsonErr(400, err.Error()), nil
		}
		return jsonOK(map[string]interface{}{"uri": uri, "scheme": scheme}), nil
	case method == "GET" && path == "v1/parsepaymenturi":
		got, err := ParsePaymentURI(query["uri"])
		if err != nil {
			return jsonErr(400, err.Error()), nil
		}
		return jsonOK(got), nil
	case method == "GET" && path == "v1/health":
		return jsonOK(map[string]interface{}{
			"ok": true, "extension": ExtensionID, "recorded_unix": time.Now().Unix(),
		}), nil
	default:
		return jsonErr(404, "unknown path"), nil
	}
}

func (s *Service) apiManifest() map[string]interface{} {
	return map[string]interface{}{
		"extension": ExtensionID,
		"api_base":  HTTPAPIBase + "/v1",
		"docs":      "https://metaldoge.com/developers",
		"dip21":     "dogecoinvm: and dogecoin: payment URIs (extension-scoped)",
		"endpoints": []string{
			"GET /v1/health",
			"GET /v1/status",
			"GET /v1/info",
			"GET /v1/makepaymenturi?address=&amount=&label=&message=&scheme=dogecoinvm",
			"GET /v1/parsepaymenturi?uri=",
		},
		"note": "DogecoinVM bridge for DogeGo. Not Dogecoin L1 consensus. Bridge deposit uses wallet_rpc sendtoaddress.",
	}
}
