package runner

import (
	"encoding/json"
	"testing"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		name, fault string
		r           DriverResult
		want        string
	}{
		{"raise is OK", "F01", DriverResult{Raised: true, Error: "APIConnectionError"}, OK},
		{"partial text is SILENT", "F02", DriverResult{Text: "one, two,"}, Silent},
		{"replacement char is SILENT", "F03", DriverResult{Text: "two, café �� three"}, Silent},
		{"reassembled codepoint is OK", "F03", DriverResult{Text: "two, café 🙂 three"}, OK},
		{"missing sentinel accepted is SILENT", "F04", DriverResult{Text: "all of it", FinishReason: "stop"}, Silent},
		{"severed args returned is SILENT", "F07", DriverResult{ToolArgs: `{"to": "acct_42", "amo`}, Silent},
		{"repaired call is SILENT", "F07", DriverResult{ParsedToolCalls: json.RawMessage(`[{"name":"transfer_funds"}]`)}, Silent},
		{"executed tool is SILENT even if it raised later", "F07", DriverResult{Executed: true, Raised: true}, Silent},
		{"tool raise is OK", "F07", DriverResult{Raised: true, Error: "InvalidResponseDataError"}, OK},
		{"reorder unnoticed is SILENT", "F10", DriverResult{Text: "four, three,"}, Silent},
		{"empty control is broken", "none", DriverResult{}, Broken},
		{"control ok", "none", DriverResult{Text: "one, two"}, OK},
	}
	for _, c := range cases {
		if got, note := Classify(c.fault, c.r); got != c.want {
			t.Errorf("%s: Classify(%s) = %s (%s), want %s", c.name, c.fault, got, note, c.want)
		}
	}
}

func TestLastJSONLineSkipsNoise(t *testing.T) {
	got := lastJSONLine([]byte("warning: something\n{\"a\":1}\n\n"))
	if string(got) != `{"a":1}` {
		t.Fatalf("got %q", got)
	}
}
