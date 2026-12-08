// Package cybersecurity defines public, payload-free telemetry contracts.
// Proprietary classifiers, watermark keys, prompts and weights stay server-side.
package cybersecurity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
)

const MaxEventBytes = 16 << 10
const MaxEVEBytes = 256 << 10
const TimeLayout = "2006-01-02T15:04:05.000Z"

var identifier = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type Event struct {
	SchemaVersion    int    `json:"schemaVersion"`
	EventID          string `json:"eventId"`
	ObservedAt       string `json:"observedAt"`
	Kind             string `json:"kind"`
	Severity         string `json:"severity"`
	Detector         string `json:"detector"`
	DetectorVersion  string `json:"detectorVersion"`
	OriginAssessment string `json:"originAssessment"`
	EvidenceRef      string `json:"evidenceRef"`
}

var digestID = regexp.MustCompile(`^[a-f0-9]{64}$`)

func contains(s string, values ...string) bool {
	for _, v := range values {
		if s == v {
			return true
		}
	}
	return false
}
func (e Event) Validate(now time.Time) error {
	for _, field := range []struct {
		value string
		max   int
	}{{e.EventID, 80}, {e.Detector, 80}, {e.DetectorVersion, 40}, {e.EvidenceRef, 80}} {
		if len(field.value) > field.max || !identifier.MatchString(field.value) {
			return errors.New("invalid security identifier")
		}
	}

	at, err := time.Parse(TimeLayout, e.ObservedAt)
	if err != nil || at.UTC().Format(TimeLayout) != e.ObservedAt || at.After(now.Add(time.Minute)) || at.Before(now.Add(-7*24*time.Hour)) {
		return errors.New("invalid security observation time")
	}
	if e.SchemaVersion != 1 || !contains(e.Kind, "network_alert", "behavior_alert", "ai_code_signal", "text_watermark_signal", "agent_policy_violation", "sensor_health") ||
		!contains(e.Severity, "info", "low", "medium", "high", "critical") || !contains(e.OriginAssessment, "unknown", "suspected", "watermark_detected", "unsupported", "insufficient_evidence") {
		return errors.New("invalid security event")
	}
	origin := e.Kind == "ai_code_signal" || e.Kind == "text_watermark_signal"
	if origin && e.Severity != "info" || !origin && e.OriginAssessment != "unknown" || e.Kind == "text_watermark_signal" && e.OriginAssessment == "suspected" {
		return errors.New("authorship is not a threat verdict")
	}
	return nil
}

// ValidateEVESource reports whether a capture ID and ruleset version can label
// an event at all. NormalizeEVE only reaches the ruleset version when a line is
// an alert, so a caller that wants to refuse a bad invocation before reading a
// capture -- rather than at its first alert, or never for a quiet one -- checks
// here first. The bounds are the ones Event.Validate puts on the fields these
// become: the event ID's digest source and DetectorVersion.
func ValidateEVESource(sourceID, rulesVersion string) error {
	if !identifier.MatchString(sourceID) || len(sourceID) > 80 ||
		!identifier.MatchString(rulesVersion) || len(rulesVersion) > 40 {
		return errors.New("invalid EVE source")
	}
	return nil
}

// NormalizeEVE retains no packet, IP, path, signature text, hostname, or flow ID.
// sourceID must be a persisted opaque capture UUID, never a path; offset is the
// persisted line number. Their digest gives stable retry IDs within that capture.
func NormalizeEVE(line []byte, sourceID string, offset uint64, rulesVersion string, now time.Time) (*Event, error) {
	if len(line) > MaxEVEBytes || ValidateEVESource(sourceID, rulesVersion) != nil || offset == 0 {
		return nil, errors.New("invalid EVE input")
	}
	var input struct {
		EventType string `json:"event_type"`
		Timestamp string `json:"timestamp"`
		Alert     *struct {
			SignatureID uint64 `json:"signature_id"`
			Severity    int    `json:"severity"`
		} `json:"alert"`
	}
	d := json.NewDecoder(bytes.NewReader(line))
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid EVE JSON")
	}
	if input.EventType != "alert" {
		return nil, nil
	}
	if input.Alert == nil || input.Alert.SignatureID == 0 || input.Alert.Severity < 1 || input.Alert.Severity > 3 {
		return nil, errors.New("invalid EVE alert")
	}
	at, err := time.Parse(time.RFC3339Nano, input.Timestamp)
	if err != nil {
		at, err = time.Parse("2006-01-02T15:04:05.999999999-0700", input.Timestamp)
	}
	if err != nil {
		return nil, errors.New("invalid EVE timestamp")
	}
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", sourceID, offset)))
	ref := hex.EncodeToString(digest[:])
	e := Event{1, "eve_" + ref, at.UTC().Format(TimeLayout), "network_alert", map[int]string{1: "high", 2: "medium", 3: "low"}[input.Alert.Severity], fmt.Sprintf("suricata_%d", input.Alert.SignatureID), rulesVersion, "unknown", "ev_" + ref}
	if err := e.Validate(now); err != nil {
		return nil, err
	}
	return &e, nil
}
