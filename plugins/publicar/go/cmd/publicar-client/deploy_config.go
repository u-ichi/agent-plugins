package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type credential struct {
	alias  string
	apiKey string
}

func publicarFile(name string) string {
	home, set := os.LookupEnv("HOME")
	if !set {
		if account, err := user.Current(); err == nil {
			home = account.HomeDir
		}
	}
	return filepath.Join(home, ".publicar", name)
}

func readJSONObject(path string) map[string]json.RawMessage {
	data, err := os.ReadFile(path)
	if err != nil {
		return make(map[string]json.RawMessage)
	}
	return decodeObject(data)
}

func writeJSONFile(path string, value any) error {
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	if err := os.WriteFile(path, data.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func environmentCredential(endpoint string, explicitProfile bool) (credential, error) {
	envURL, envKey := os.Getenv("PUBLICAR_URL"), os.Getenv("PUBLICAR_API_KEY")
	if envURL != "" && canonicalOrigin(envURL) != endpoint {
		return credential{}, failCommand("env-endpoint-mismatch", "PUBLICAR_URL (%s) が repo の保存 endpoint (%s) と一致しません。環境変数による endpoint override は行いません", envURL, endpoint)
	}
	if explicitProfile {
		return credential{}, nil
	}
	if envURL != "" {
		if envKey == "" {
			return credential{}, failCommand("env-credential-unverifiable", "PUBLICAR_URL に対応する PUBLICAR_API_KEY がありません")
		}
		return credential{aliasFromOrigin(endpoint), envKey}, nil
	}
	if envKey != "" {
		return credential{}, failCommand("env-credential-unverifiable", "PUBLICAR_API_KEY 単独では endpoint との origin 照合ができません")
	}
	return credential{}, nil
}

func profileCredential(alias string, rawKey json.RawMessage) (credential, error) {
	var key string
	if json.Unmarshal(rawKey, &key) != nil || trimJS(key) == "" {
		return credential{}, failCommand("credential-invalid", "profile %s の api_key が欠落または空です", alias)
	}
	return credential{alias, key}, nil
}

func resolveCredential(endpoint string, options deployOptions, selecting bool) (credential, error) {
	profileName, explicit := options["profile"]
	cred, err := environmentCredential(endpoint, explicit)
	if err != nil || cred.apiKey != "" {
		return cred, err
	}
	store := readJSONObject(publicarFile("profiles.json"))
	if explicit {
		profiles := decodeObject(store["profiles"])
		if !jsonTruthy(profiles[profileName]) {
			return credential{}, failCommand("credential-not-found", "profile がありません: %s", profileName)
		}
		entry := decodeObject(profiles[profileName])
		if profileOrigin(entry) != endpoint {
			if selecting {
				return credential{}, failCommand("credential-origin-mismatch", "profile %s の origin が指定 origin (%s) と一致しません", profileName, endpoint)
			}
			return credential{}, failCommand("credential-origin-mismatch", "profile %s の origin が repo の保存 endpoint (%s) と一致しません。endpoint は変更しません", profileName, endpoint)
		}
		return profileCredential(profileName, entry["api_key"])
	}

	aliases, entry := matchingProfiles(store["profiles"], endpoint)
	switch len(aliases) {
	case 0:
		if selecting {
			return credential{}, nil
		}
		return credential{}, failCommand("credential-not-found", "保存 endpoint (%s) と一致する credential profile がありません", endpoint)
	case 1:
		return profileCredential(aliases[0], entry["api_key"])
	default:
		prefix := "保存 endpoint"
		if selecting {
			prefix = "origin"
		}
		return credential{}, failCommand("profile-ambiguous", "%s (%s) に複数の profile (%s) が一致します。--profile で指定してください", prefix, endpoint, strings.Join(aliases, ", "))
	}
}

// Keep file order for named aliases and JavaScript's numeric ordering for index keys.
func matchingProfiles(data json.RawMessage, endpoint string) ([]string, map[string]json.RawMessage) {
	profiles := decodeObject(data)
	if len(profiles) == 0 {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	_, _ = decoder.Token()
	var aliases []string
	var match map[string]json.RawMessage
	for decoder.More() {
		key, _ := decoder.Token()
		var raw json.RawMessage
		_ = decoder.Decode(&raw)
		alias := key.(string)
		// JSON.parse retains the last value for a duplicate key and its first position.
		entry := decodeObject(profiles[alias])
		delete(profiles, alias)
		if profileOrigin(entry) == endpoint {
			aliases = append(aliases, alias)
			match = entry
		}
	}
	sort.SliceStable(aliases, func(i, j int) bool {
		return profileIndex(aliases[i]) < profileIndex(aliases[j])
	})
	return aliases, match
}

func profileIndex(alias string) uint64 {
	index, err := strconv.ParseUint(alias, 10, 32)
	if err == nil && strconv.FormatUint(index, 10) == alias {
		return index
	}
	return 1<<32 - 1
}

func selectEndpoint(repo deployRepo, options deployOptions, allowOverwrite bool) (string, string, error) {
	raw, present := options["origin"]
	if !present {
		return "", "", failCommand("usage", "--origin <url> が必要です")
	}
	endpoint := canonicalOrigin(raw)
	if endpoint == "" {
		return "", "", failCommand("endpoint-invalid", "endpoint は canonical origin (https、localhost のみ http 可、path/query/fragment/userinfo なし) で指定してください: %s", raw)
	}
	current, err := repo.readEndpoint()
	if err != nil {
		return "", "", err
	}
	if !allowOverwrite && current != "" && current != endpoint {
		return "", "", failCommand("endpoint-already-set", "endpoint は設定済みです (%s)。変更は change を使ってください", current)
	}
	cred, err := resolveCredential(endpoint, options, true)
	if err != nil {
		return "", "", err
	}
	alias := cred.alias
	if cred.apiKey == "" {
		key, err := cliAuthFlow(endpoint, options)
		if err != nil {
			return "", "", err
		}
		alias, err = saveProfile(endpoint, key)
		if err != nil {
			return "", "", err
		}
	}
	_, err = repo.gitConfig("publicar.endpoint", endpoint)
	return endpoint, alias, err
}

func saveProfile(origin, apiKey string) (string, error) {
	path := publicarFile("profiles.json")
	store := readJSONObject(path)
	profiles := decodeObject(store["profiles"])
	base := aliasFromOrigin(origin)
	alias := base
	for suffix := 2; jsonTruthy(profiles[alias]); suffix++ {
		if profileOrigin(decodeObject(profiles[alias])) == origin {
			break
		}
		alias = fmt.Sprintf("%s-%d", base, suffix)
	}
	profiles[alias], _ = json.Marshal(struct {
		URL    string `json:"url"`
		APIKey string `json:"api_key"`
	}{origin, apiKey})
	current := store["current"]
	if jsonNull(current) {
		current, _ = json.Marshal(alias)
	}
	return alias, writeJSONFile(path, struct {
		Current  json.RawMessage            `json:"current"`
		Profiles map[string]json.RawMessage `json:"profiles"`
	}{current, profiles})
}

func aliasFromOrigin(origin string) string {
	_, host, _ := strings.Cut(origin, "://")
	if strings.HasPrefix(host, "[") {
		ip, _, _ := strings.Cut(host[1:], "]")
		return ip
	}
	host, _, _ = strings.Cut(host, ":")
	alias, _, _ := strings.Cut(strings.TrimPrefix(host, "publicar."), ".")
	if alias == "" {
		return host
	}
	return alias
}

func profileOrigin(entry map[string]json.RawMessage) string {
	var raw string
	_ = json.Unmarshal(entry["url"], &raw)
	return canonicalOrigin(raw)
}

func decodeObject(data json.RawMessage) map[string]json.RawMessage {
	var object map[string]json.RawMessage
	_ = json.Unmarshal(data, &object)
	if object == nil {
		object = make(map[string]json.RawMessage)
	}
	return object
}
