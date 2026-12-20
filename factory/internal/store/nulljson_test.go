package store

import (
	"encoding/json"
	"testing"
)

func TestNullEnumJSON(t *testing.T) {
	b, _ := json.Marshal(struct {
		A NullAgentRole
		B NullBlastRadius
	}{NullAgentRole{AgentRole: AgentRoleRefine, Valid: true}, NullBlastRadius{}})
	if string(b) != `{"A":"refine","B":null}` {
		t.Fatal(string(b))
	}
}
