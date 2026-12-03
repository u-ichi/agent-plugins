package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var publicarTransport = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return transport
}()

// RoundTrip sends one request and exposes every redirect response, even if its Location is malformed.
func apiRequest(endpoint, apiKey, path, contentType string, content []byte) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+path, bytes.NewReader(content))
	if err != nil {
		return nil, failCommand("http-unreachable", "endpoint へ接続できません: %s", endpoint)
	}
	request.Header.Set("Authorization", "Bearer "+apiKey)
	request.Header.Set("Content-Type", contentType)
	response, err := publicarTransport.RoundTrip(request)
	if err != nil {
		return nil, failCommand("http-unreachable", "endpoint へ接続できません: %s", endpoint)
	}
	defer response.Body.Close()
	requestPath, _, _ := strings.Cut(path, "?")
	if isRedirect(response.StatusCode) {
		return nil, failCommand("http-redirect-blocked", "endpoint が redirect (%d) を返しました。origin を越える転送は行いません (%s)", response.StatusCode, requestPath)
	}
	body, err := io.ReadAll(response.Body)
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
	if err != nil || !json.Valid(body) {
		body = nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		apiError := decodeObject(body)["error"]
		message := ""
		if !jsonNull(apiError) {
			message = jsonString(apiError)
		}
		return nil, failCommand("http-error", "API が失敗しました: %d %s (%s)", response.StatusCode, message, requestPath)
	}
	return body, nil
}

func isRedirect(status int) bool {
	return status >= 300 && status < 400
}

func cliAuthFlow(origin string, options deployOptions) (string, error) {
	var data [32]byte
	rand.Read(data[:])
	state := base64.RawURLEncoding.EncodeToString(data[:])
	authURL := origin + "/auth/cli?state=" + state
	_, _ = os.Stderr.WriteString("auth_url: " + authURL + "\n")
	if _, noOpen := options["no-open"]; !noOpen {
		opener := "xdg-open"
		if runtime.GOOS == "darwin" {
			opener = "open"
		}
		command := exec.Command(opener, authURL)
		if err := command.Start(); err == nil {
			go func() { _ = command.Wait() }()
		}
	}
	interval := pollMillis(options, "poll-interval-ms", 3000)
	if !(interval >= 1 && interval <= 2147483647) {
		interval = 1
	}
	deadline := float64(time.Now().UnixMilli()) + pollMillis(options, "poll-timeout-ms", 300000)
	for float64(time.Now().UnixMilli()) < deadline {
		key, err := pollAuth(origin, state)
		if err != nil || key != "" {
			return key, err
		}
		time.Sleep(time.Duration(interval) * time.Millisecond)
	}
	return "", failCommand("auth-timeout", "認証がタイムアウトしました")
}

func pollAuth(origin, state string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/auth/cli/poll?state="+state, nil)
	if err != nil {
		return "", failCommand("auth-unreachable", "認証エンドポイントへ接続できません: %s", origin)
	}
	response, err := publicarTransport.RoundTrip(request)
	if err != nil {
		return "", failCommand("auth-unreachable", "認証エンドポイントへ接続できません: %s", origin)
	}
	defer response.Body.Close()
	switch {
	case isRedirect(response.StatusCode):
		return "", failCommand("http-redirect-blocked", "認証エンドポイントが redirect を返しました。origin を越える転送は行いません")
	case response.StatusCode == http.StatusNotFound:
		return "", failCommand("auth-expired", "認証 state が無効または期限切れです")
	case response.StatusCode != http.StatusOK:
		return "", nil
	}

	data, err := io.ReadAll(response.Body)
	if err != nil {
		return "", err
	}
	var body json.RawMessage
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &body); err != nil {
		return "", err
	}
	if jsonNull(body) {
		return "", failCommand("internal", "Cannot read properties of null (reading 'status')")
	}
	auth := decodeObject(body)
	var status, key string
	_ = json.Unmarshal(auth["status"], &status)
	if status == "completed" && json.Unmarshal(auth["api_key"], &key) == nil && trimJS(key) != "" {
		return key, nil
	}
	return "", failCommand("auth-failed", "認証レスポンスが不正です (api_key 欠落または空)")
}

func pollMillis(options deployOptions, name string, fallback float64) float64 {
	value, present := options[name]
	if !present {
		return fallback
	}
	value = trimJS(value)
	if value == "" {
		return 0
	}
	// Number accepts base-prefixed integers in addition to decimal values.
	if len(value) > 2 && value[0] == '0' && strings.ContainsRune("xXoObB", rune(value[1])) {
		if parsed, err := strconv.ParseUint(value, 0, 64); err == nil {
			return float64(parsed)
		}
	}
	if strings.Contains(value, "_") {
		value = "NaN"
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil && !math.IsInf(parsed, 0) {
		return math.NaN()
	}
	return parsed
}

func encodeURIComponent(value string) string {
	const hex = "0123456789ABCDEF"
	var encoded strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("-_.!~*'()", rune(b)) {
			encoded.WriteByte(b)
			continue
		}
		encoded.WriteByte('%')
		encoded.WriteByte(hex[b>>4])
		encoded.WriteByte(hex[b&15])
	}
	return encoded.String()
}

func jsonNull(value json.RawMessage) bool {
	return len(value) == 0 || string(value) == "null"
}

func jsonTruthy(value json.RawMessage) bool {
	if jsonNull(value) || string(value) == "false" || string(value) == `""` {
		return false
	}
	if value[0] == '-' || value[0] >= '0' && value[0] <= '9' {
		number, _ := strconv.ParseFloat(string(value), 64)
		return number != 0
	}
	return true
}

// API error messages and project paths use JavaScript's string coercion.
func jsonString(value json.RawMessage) string {
	if jsonNull(value) {
		return "null"
	}
	switch value[0] {
	case '"':
		var str string
		_ = json.Unmarshal(value, &str)
		return str
	case '{':
		return "[object Object]"
	case '[':
		var entries []json.RawMessage
		_ = json.Unmarshal(value, &entries)
		parts := make([]string, len(entries))
		for i, entry := range entries {
			if !jsonNull(entry) {
				parts[i] = jsonString(entry)
			}
		}
		return strings.Join(parts, ",")
	case 't', 'f':
		return string(value)
	default:
		number, _ := strconv.ParseFloat(string(value), 64)
		encoded, err := json.Marshal(number)
		if err != nil {
			return strings.ReplaceAll(strconv.FormatFloat(number, 'g', -1, 64), "Inf", "Infinity")
		}
		return string(encoded)
	}
}
