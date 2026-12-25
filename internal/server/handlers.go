package server

import (
	"io"
	"net/http"
	"strconv"
	"strings"

	"nord-api/internal/cache"
)

const (
	catalogCacheControl = "public, max-age=300"
	catalogMethods      = "GET, HEAD, OPTIONS"
)

func NewMux(store *cache.Store) http.Handler {
	healthHandler := func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Cache-Control", "no-store")
		response.Header().Set("Content-Type", "text/plain; charset=utf-8")
		response.Header().Set("X-Content-Type-Options", "nosniff")
		if request.Method == http.MethodHead {
			response.Header().Set("Content-Length", "2")
			response.WriteHeader(http.StatusOK)
			return
		}
		_, _ = io.WriteString(response, "OK")
	}

	catalogHandler := func(response http.ResponseWriter, request *http.Request) {
		headers := response.Header()
		values := make([]string, 0, 12)
		set := func(name, value string) {
			i := len(values)
			values = append(values, value)
			headers[name] = values[i : i+1 : i+1]
		}
		set("Access-Control-Allow-Headers", "If-None-Match")
		set("Access-Control-Allow-Methods", catalogMethods)
		set("Access-Control-Allow-Origin", "*")
		set("Access-Control-Max-Age", "86400")
		if request.Method == http.MethodOptions {
			set("Allow", catalogMethods)
			response.WriteHeader(http.StatusNoContent)
			return
		}
		data := store.Get()
		if data == nil {
			writeJSONError(response, request.Method, http.StatusServiceUnavailable, "Initializing")
			return
		}
		set("Vary", "Accept-Encoding")
		payload, encoding, length := selectPayload(request.Header["Accept-Encoding"], data)
		if payload == nil {
			writeJSONError(response, request.Method, http.StatusNotAcceptable, "No acceptable encoding")
			return
		}
		set("Access-Control-Expose-Headers", "ETag")
		set("Cache-Control", catalogCacheControl)
		set("Content-Type", "application/json; charset=utf-8")
		set("Etag", data.ETag)
		set("X-Content-Type-Options", "nosniff")
		for _, value := range request.Header["If-None-Match"] {
			if matchesIfNoneMatch(value, data.ETag) {
				response.WriteHeader(http.StatusNotModified)
				return
			}
		}
		if encoding != "" {
			set("Content-Encoding", encoding)
		}
		set("Content-Length", length)
		if request.Method == http.MethodHead {
			response.WriteHeader(http.StatusOK)
			return
		}

		response.WriteHeader(http.StatusOK)
		_, _ = response.Write(payload)
	}

	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.RawPath != "" {
			response.WriteHeader(http.StatusNotFound)
			return
		}
		switch request.URL.Path {
		case "/health":
			if request.Method == http.MethodGet || request.Method == http.MethodHead {
				healthHandler(response, request)
				return
			}
			response.Header().Set("Allow", "GET, HEAD")
		case "/api/servers":
			switch request.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				catalogHandler(response, request)
				return
			}
			response.Header().Set("Allow", catalogMethods)
		default:
			response.WriteHeader(http.StatusNotFound)
			return
		}
		response.WriteHeader(http.StatusMethodNotAllowed)
	})
}

func writeJSONError(response http.ResponseWriter, method string, status int, message string) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	body := `{"error":` + strconv.Quote(message) + "}\n"
	response.Header().Set("Content-Length", strconv.Itoa(len(body)))
	response.WriteHeader(status)
	if method != http.MethodHead {
		_, _ = io.WriteString(response, body)
	}
}

func matchesIfNoneMatch(value string, etag string) bool {
	if value == "" {
		return false
	}

	target := removeWeakPrefix(etag)
	for value != "" {
		value = strings.TrimSpace(value)
		if value == "*" {
			return true
		}
		if strings.HasPrefix(value, ",") {
			value = value[1:]
			continue
		}
		value = removeWeakPrefix(value)
		if !strings.HasPrefix(value, `"`) {
			return false
		}
		end := strings.IndexByte(value[1:], '"')
		if end < 0 {
			return false
		}
		candidate := value[:end+2]
		value = strings.TrimSpace(value[end+2:])
		if value != "" && value[0] != ',' {
			return false
		}
		if candidate == target {
			return true
		}
	}
	return false
}

func removeWeakPrefix(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && strings.EqualFold(value[:2], "W/") {
		return strings.TrimSpace(value[2:])
	}
	return value
}

func selectPayload(values []string, data *cache.Data) ([]byte, string, string) {
	br, gzip, identity, wildcard := -1, -1, -1, -1
	for _, value := range values {
		for item := range strings.SplitSeq(value, ",") {
			name, parameters, hasQuality := strings.Cut(item, ";")
			name = strings.TrimSpace(name)
			quality := 1000
			if hasQuality {
				quality = parseQuality(parameters)
			}
			switch {
			case strings.EqualFold(name, "br"):
				br = max(br, quality)
			case strings.EqualFold(name, "gzip"), strings.EqualFold(name, "x-gzip"):
				gzip = max(gzip, quality)
			case strings.EqualFold(name, "identity"):
				identity = max(identity, quality)
			case name == "*":
				wildcard = max(wildcard, quality)
			}
		}
	}
	if br < 0 {
		br = wildcard
	}
	if gzip < 0 {
		gzip = wildcard
	}
	if data.BrotliPayload == nil {
		br = 0
	}
	if data.GzipPayload == nil {
		gzip = 0
	}
	if br > 0 && br >= gzip && br >= identity {
		return data.BrotliPayload, "br", data.BrotliLength
	}
	if gzip > 0 && gzip >= identity {
		return data.GzipPayload, "gzip", data.GzipLength
	}
	if identity == 0 || (identity < 0 && wildcard == 0) {
		return nil, "", ""
	}
	return data.RawPayload, "", data.RawLength
}

func parseQuality(parameters string) int {
	key, value, ok := strings.Cut(parameters, "=")
	if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") {
		return 0
	}
	value = strings.TrimSpace(value)
	if len(value) == 0 || len(value) > 5 || (value[0] != '0' && value[0] != '1') || (len(value) > 1 && value[1] != '.') {
		return 0
	}
	q := int(value[0]-'0') * 1000
	place := 100
	for i := 2; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0
		}
		q += int(value[i]-'0') * place
		place /= 10
	}
	if q > 1000 {
		return 0
	}
	return q
}
