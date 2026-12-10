package service

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestRestoredNumericProbePromptContract(t *testing.T) {
	prompt, err := numericProbePrompt(308, []int{1, 1, 1, 1, 1})
	if err != nil {
		t.Fatal(err)
	}
	const want = "adfa9c2986a8e9cdd3c1f5c7426e2ab872f3a84e5dbbb8a272add54a6bd86efb"
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(prompt))); got != want {
		t.Fatalf("ModelTrace browser/server prompt mismatch: %s", got)
	}
	for _, count := range []int{0, 307, 343} {
		if _, err := numericProbePrompt(count, []int{0, 0, 0, 0, 0}); err == nil {
			t.Fatalf("accepted count %d", count)
		}
	}
	for _, variant := range [][]int{nil, {0, 0, 0, 0}, {-1, 0, 0, 0, 0}, {0, 0, 0, 0, 3}} {
		if _, err := numericProbePrompt(308, variant); err == nil {
			t.Fatalf("accepted variant %v", variant)
		}
	}
}

func TestRestoredStateProbeRejectsIncompleteAndUnexpectedTools(t *testing.T) {
	if _, err := readProbeCompletion(strings.NewReader("data: {\"type\":\"response.incomplete\"}\n\n")); err == nil {
		t.Fatal("accepted incomplete response")
	}
	body := `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","name":"unexpected","call_id":"abc","arguments":"{}"}]}}` + "\n\n"
	completion, err := readProbeCompletion(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := completion.validToolCall(); id != "" {
		t.Fatal("accepted arbitrary tool")
	}
	body = strings.ReplaceAll(body, "unexpected", "check_ready")
	completion, err = readProbeCompletion(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := completion.validToolCall(); id != "abc" {
		t.Fatal("rejected expected readiness tool")
	}
}
