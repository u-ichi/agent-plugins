package main

import (
	"encoding/json"
	"testing"
)

func TestPublicarIntent(t *testing.T) {
	for _, tc := range []struct {
		content string
		want    bool
	}{
		{`"PUBLISH して"`, true},
		{`[{"text":"共有して"}]`, true},
		{`[{"text":"deploy"},{"text":"して"}]`, false},
	} {
		got, err := hasPublicarIntent(json.RawMessage(tc.content))
		if err != nil || got != tc.want {
			t.Errorf("hasPublicarIntent(%s) = %v, %v; want %v", tc.content, got, err, tc.want)
		}
	}
}

func TestPreviousSkillWithoutIntent(t *testing.T) {
	var records []transcriptRecord
	err := json.Unmarshal([]byte(`[
		{"uuid":"older","message":{"role":"assistant","content":[
			{"type":"tool_use","name":"Skill","input":{"skill":"older:skill"}}
		]}},
		{"uuid":"linked","message":{"role":"assistant","content":[
			{"type":"tool_use","name":"Skill","input":{"skill":"linked:first"}},
			{"type":"tool_use","name":"Skill","input":{"skill":"linked:last"}},
			{"type":"tool_use","name":"Skill","input":{"skill":"publicar-deploy"}}
		]}},
		{"uuid":"unrelated","message":{"role":"assistant","content":[
			{"type":"tool_use","name":"Skill","input":{"skill":"unrelated:newest"}}
		]}},
		{"promptId":"other","sourceToolAssistantUUID":"unrelated"},
		{"promptId":"current","sourceToolAssistantUUID":"linked"},
		{"promptId":"current","sourceToolAssistantUUID":"older"}
	]`), &records)
	if err != nil {
		t.Fatal(err)
	}

	got, err := previousSkillWithoutIntent(records, "current", "publicar-deploy")
	if err != nil || got != "linked:last" {
		t.Fatalf("previous skill = %q, %v; want linked:last", got, err)
	}
}
