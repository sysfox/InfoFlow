package authmod

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestUserJSONIncludesIsSystemAdmin(t *testing.T) {
	u := User{
		ID:            uuid.New(),
		Email:         "admin@example.com",
		Name:          "Admin",
		AvatarColor:   "#3f76ff",
		IsActive:      true,
		IsSystemAdmin: true,
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	}
	raw, err := json.Marshal(u)
	if err != nil {
		t.Fatalf("marshal User: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal User map: %v", err)
	}
	val, ok := m["is_system_admin"]
	if !ok {
		t.Fatalf("expected is_system_admin key in JSON: %s", string(raw))
	}
	if b, ok := val.(bool); !ok || !b {
		t.Fatalf("expected is_system_admin=true, got %#v", val)
	}
}
