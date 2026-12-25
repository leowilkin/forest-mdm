package agentd

import "encoding/json"

// rbOf wraps a memory the way the agent hands it to a platform, without a file behind it.
func rbOf(m memory) *rollback { return &rollback{mem: m} }

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
