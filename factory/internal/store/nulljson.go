package store

import "encoding/json"

// Hand-written (sqlc leaves other files in this package alone): nullable
// enums go out as the value or null, not sqlc's {"x": …, "valid": …}.

func (n NullAgentRole) MarshalJSON() ([]byte, error)   { return nullJSON(string(n.AgentRole), n.Valid) }
func (n NullBlastRadius) MarshalJSON() ([]byte, error) { return nullJSON(string(n.BlastRadius), n.Valid) }

func nullJSON(v string, valid bool) ([]byte, error) {
	if !valid {
		return []byte("null"), nil
	}
	return json.Marshal(v)
}
