package ingest

import (
	_ "embed"
	"encoding/json"
	"log/slog"
	"sync"
)

// trapNamesJSON lists notifications from published MIBs, generated from their text. It holds
// names and numbers only, and an unknown OID simply shows as its number.
//
//go:embed trapnames.json
var trapNamesJSON []byte

var loadTrapNames = sync.OnceValue(func() map[string]string {
	names := map[string]string{}
	if err := json.Unmarshal(trapNamesJSON, &names); err != nil {
		slog.Error("read trap names", "error", err)
	}
	return names
})

// TrapName returns a notification's name, or nothing if it isn't known.
func TrapName(oid string) string { return loadTrapNames()[oid] }
