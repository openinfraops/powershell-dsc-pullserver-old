package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Resource is one resource of a StatusData entry, as the scripts return it.
type Resource = map[string]any

// statusEntry is one StatusData element of a report. The server reads the keys
// MetaData (without it the report does not update the node), CurrentChecksum
// (the applied version, and the identity drift is recorded under) and both
// resource lists.
type statusEntry map[string]any

// Keys the engine reads or writes in an entry.
const (
	entryMetaData    = "MetaData"
	entryChecksum    = "CurrentChecksum"
	entryStatus      = "Status"
	entryReboot      = "RebootRequested"
	entryStartDate   = "StartDate"
	entryInState     = "ResourcesInDesiredState"
	entryOutOfState  = "ResourcesNotInDesiredState"
	entryFlagTrue    = "True"
	entryFlagFalse   = "False"
	errNoMetaDataMsg = "status entry without MetaData"
)

// decodeStatusEntry parses the entry a script returned. More than one element, a
// value that is not a JSON object, a missing MetaData or a resource list that is
// not a list is malformed. No element at all is not an error: the entry is nil.
func decodeStatusEntry(data []string) (statusEntry, error) {
	if len(data) == 0 {
		return nil, nil
	}
	if len(data) > 1 {
		return nil, fmt.Errorf("%d status entries, want one", len(data))
	}
	var entry statusEntry
	if err := json.Unmarshal([]byte(data[0]), &entry); err != nil {
		return nil, fmt.Errorf("status entry is not a JSON object: %w", err)
	}
	if _, ok := entry[entryMetaData].(string); !ok {
		return nil, errors.New(errNoMetaDataMsg)
	}
	for _, key := range []string{entryInState, entryOutOfState} {
		if _, ok := entry[key].([]any); !ok {
			return nil, fmt.Errorf("status entry: %s is not a list", key)
		}
	}
	return entry, nil
}

// observedEntry is an entry the agent builds itself: a minimal one when a script
// gave none (no resources), or the result of a consistency check.
func observedEntry(in, out []Resource) statusEntry {
	return statusEntry{entryMetaData: "", entryInState: resourceList(in), entryOutOfState: resourceList(out)}
}

// withoutResources empties both lists. A refresh that applied nothing must not
// send the lists of the last run again: a resource with StateChanged = true would
// look like new drift, and the compliant ones would close a drift that is still
// there.
func (s statusEntry) withoutResources() statusEntry {
	s[entryInState] = resourceList(nil)
	s[entryOutOfState] = resourceList(nil)
	return s
}

// startDate returns the start of the run the entry describes (zero when unknown).
func (s statusEntry) startDate() time.Time {
	text, _ := s[entryStartDate].(string)
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}
	}
	return t
}

// encodeStatusEntry sets the status, the checksum and the reboot flag of the
// report on the entry and returns the StatusData of the report: one JSON string.
func encodeStatusEntry(entry statusEntry, status, checksum string, reboot bool) ([]string, error) {
	entry[entryStatus] = status
	entry[entryChecksum] = checksum
	entry[entryReboot] = entryFlagFalse
	if reboot {
		entry[entryReboot] = entryFlagTrue
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return nil, fmt.Errorf("encode status entry: %w", err)
	}
	return []string{string(raw)}, nil
}

// resourceList makes a list that is serialised as [] and never as null.
func resourceList(items []Resource) []any {
	out := make([]any, 0, len(items))
	for _, r := range items {
		out = append(out, r)
	}
	return out
}
