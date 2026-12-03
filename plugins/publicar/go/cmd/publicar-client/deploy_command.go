package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

type commandError struct {
	Code    string          `json:"error"`
	Message string          `json:"message"`
	Created *createdProject `json:"created,omitempty"`
}

func (e *commandError) Error() string { return e.Message }

func failCommand(code, format string, args ...any) error {
	return &commandError{Code: code, Message: fmt.Sprintf(format, args...)}
}

func runDeployCommand(args []string) int {
	command := "(なし)"
	if len(args) != 0 {
		command, args = args[0], args[1:]
	}
	result, err := deployCommand(command, args)
	if err != nil {
		var failure *commandError
		if !errors.As(err, &failure) {
			failure = &commandError{Code: "internal", Message: err.Error()}
		}
		encoder := json.NewEncoder(os.Stderr)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(struct {
			OK bool `json:"ok"`
			*commandError
		}{false, failure})
		return 1
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(result)
	return 0
}

// Presence is significant for string options, including an explicitly empty value.
type deployOptions map[string]string

func parseDeployOptions(args []string) (deployOptions, error) {
	options := make(deployOptions)
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--" {
			if len(args) == 0 {
				break
			}
			arg = args[0]
		} else if strings.HasPrefix(arg, "--") {
			name, value, inline := strings.Cut(arg[2:], "=")
			switch name {
			case "no-open":
				if inline {
					return nil, failCommand("usage", "Option '--no-open' does not take an argument")
				}
			case "artifact", "origin", "profile", "title", "project-id", "bundle-root", "poll-interval-ms", "poll-timeout-ms":
				if !inline {
					if len(args) == 0 {
						return nil, failCommand("usage", "Option '--%s <value>' argument missing", name)
					}
					value, args = args[0], args[1:]
					if isOption(value) {
						return nil, failCommand("usage", "Option '--%[1]s' argument is ambiguous.\nDid you forget to specify the option argument for '--%[1]s'?\nTo specify an option argument starting with a dash use '--%[1]s=-XYZ'.", name)
					}
				}
			default:
				if name == "" {
					return nil, failCommand("usage", "Unknown option '%s'", arg)
				}
				return nil, failCommand("usage", "Unknown option '--%s'", name)
			}
			options[name] = value
			continue
		} else if isOption(arg) {
			return nil, failCommand("usage", "Unknown option '%s'", string([]rune(arg)[:2]))
		}
		return nil, failCommand("usage", "Unexpected argument '%s'. This command does not take positional arguments", arg)
	}
	if _, present := options["artifact"]; !present {
		return nil, failCommand("usage", "--artifact <path> が必要です")
	}
	return options, nil
}

func isOption(arg string) bool {
	return len(arg) > 1 && arg[0] == '-'
}

type deployResult struct {
	OK       bool    `json:"ok"`
	Command  string  `json:"command"`
	Repo     string  `json:"repo"`
	Endpoint string  `json:"endpoint,omitempty"`
	Profile  *string `json:"profile,omitempty"`
	*deployedSite
}

func deployCommand(command string, args []string) (deployResult, error) {
	options, err := parseDeployOptions(args)
	if err != nil {
		return deployResult{}, err
	}
	switch command {
	case "select", "change", "resolve", "clear":
	case "create-and-deploy":
		if _, present := options["project-id"]; present {
			return deployResult{}, failCommand("usage", "create-and-deploy は project を新規作成します。既存 project へは deploy --project-id を使ってください")
		}
	case "deploy":
		if trimJS(options["project-id"]) == "" {
			return deployResult{}, failCommand("usage", "--project-id <id> に空でない project ID が必要です")
		}
	default:
		return deployResult{}, failCommand("usage", "不明な command です: %s", command)
	}

	repo, err := resolveDeployRepo(options["artifact"])
	if err != nil {
		return deployResult{}, err
	}
	result := deployResult{OK: true, Command: command, Repo: repo.toplevel}
	switch command {
	case "clear":
		_, _ = repo.gitConfig("--unset", "publicar.endpoint")
		return result, nil
	case "select", "change":
		endpoint, profile, err := selectEndpoint(repo, options, command == "change")
		result.Endpoint, result.Profile = endpoint, &profile
		return result, err
	}

	if command != "resolve" && repo.isDir {
		message := "deploy はファイル (.html/.htm/.zip) を指定してください"
		if command == "create-and-deploy" {
			message = "create-and-deploy はファイル (.html/.htm/.zip) を指定してください。directory バンドルは publish 済み HTML を渡してください"
		}
		return deployResult{}, failCommand("artifact-unsupported", "%s", message)
	}
	endpoint, err := repo.readEndpoint()
	if err != nil {
		return deployResult{}, err
	}
	if endpoint == "" {
		message := fmt.Sprintf("repo (%s) に publicar.endpoint が未設定です。select で保存してください", repo.toplevel)
		if command == "create-and-deploy" {
			message += " (CI では実行前に git config --local publicar.endpoint を設定)"
		}
		return deployResult{}, failCommand("endpoint-not-set", "%s", message)
	}
	result.Endpoint = endpoint
	if command == "resolve" {
		credential, err := resolveCredential(endpoint, options, false)
		result.Profile = &credential.alias
		return result, err
	}
	profile, deployment, err := deployArtifact(repo, endpoint, options, command == "create-and-deploy")
	result.Profile, result.deployedSite = &profile, deployment
	return result, err
}
