package instructionrefresh

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

type agySystemMessage struct {
	SystemMessage string `json:"systemMessage"`
}

type agyInjectStep struct {
	SystemMessage agySystemMessage `json:"systemMessage"`
}

// agyPreInvocationOutput matches Antigravity's strict protojson schema for PreInvocation hooks.
type agyPreInvocationOutput struct {
	InjectSteps         []agyInjectStep `json:"injectSteps"`
	TerminationBehavior string          `json:"terminationBehavior"`
}

func isAntigravityEvent(event object) bool {
	hook := firstNonEmpty(stringValue(event["hook_event_name"]), stringValue(event["hookEventName"]))
	if hook == "PreInvocation" {
		return true
	}
	if hook != "" {
		return false
	}
	_, hasInv := event["invocationNum"]
	_, hasCamelSession := event["sessionId"]
	return hasInv || hasCamelSession
}

func writeEmptyAntigravityJSON(output io.Writer) int {
	_, _ = io.WriteString(output, "{}\n")
	return 0
}

func runAntigravity(event object, output io.Writer) int {
	env := buildEnvironment(event)
	if !env.projects {
		return writeEmptyAntigravityJSON(output)
	}
	source, sourcePath := env.projectSource()
	if source == "" {
		return writeEmptyAntigravityJSON(output)
	}
	rev := sourceRevisionOrDigest(source)
	if rev == "" {
		return writeEmptyAntigravityJSON(output)
	}
	stateFile := env.stateFile()
	if stateFile == "" {
		return writeEmptyAntigravityJSON(output)
	}
	message, _ := editState(stateFile, func(s *state) string {
		if s.SourceRevision == nil {
			if initRev := strings.TrimSpace(os.Getenv("ORCA_INITIAL_INSTRUCTIONS_REVISION")); initRev != "" {
				s.SourceRevision = &initRev
				s.InitialDelivered = true
				if initRev == rev {
					s.Instructions = &source
					return ""
				}
			}
		}
		if s.SourceRevision == nil {
			s.SourceRevision = &rev
			s.Instructions = &source
			s.InitialDelivered = true
			return initialIntro + source
		}
		if *s.SourceRevision != rev {
			s.SourceRevision = &rev
			s.Instructions = &source
			s.InitialDelivered = true
			return fmt.Sprintf(
				"プロジェクト指示が更新されたので、hook が今の全文を差し込みます（%s）。以前のものの代わりにこれに従ってください。\n\n%s",
				sourcePath,
				source,
			)
		}
		return ""
	})
	if message != "" {
		resp := agyPreInvocationOutput{
			InjectSteps: []agyInjectStep{
				{SystemMessage: agySystemMessage{SystemMessage: message}},
			},
			TerminationBehavior: "",
		}
		_ = json.NewEncoder(output).Encode(resp)
		return 0
	}
	return writeEmptyAntigravityJSON(output)
}
