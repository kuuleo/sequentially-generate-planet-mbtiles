package update

import (
	"testing"
	"time"
)

// seqPath is the only arithmetic between a sequence number and a URL, and an
// off-by-one or a mis-split downloads the wrong day's edits silently -- the
// build succeeds and the data is wrong.
func TestSeqPath(t *testing.T) {
	cases := map[int]string{
		5018:      "000/005/018",
		1:         "000/000/001",
		999:       "000/000/999",
		1000:      "000/001/000",
		999999999: "999/999/999",
	}
	for seq, want := range cases {
		if got := seqPath(seq); got != want {
			t.Errorf("seqPath(%d) = %q, want %q", seq, got, want)
		}
	}
}

// Verified against the live server on 2026-12-28: sequence 5018 for
// north-america returned 200 at this exact path.
func TestChangeURLsRangeIsExclusiveOfTheLocalSequence(t *testing.T) {
	got := ChangeURLs("north-america", 5016, 5018)
	want := []string{
		geofabrik + "/north-america-updates/000/005/017.osc.gz",
		geofabrik + "/north-america-updates/000/005/018.osc.gz",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d urls, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("url %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// The local sequence is one we ALREADY have, so it must not be fetched again.
// Applying a diff twice is not a no-op: a creation becomes a conflict and a
// deletion of something already gone is an error.
func TestChangeURLsEmptyWhenUpToDate(t *testing.T) {
	if got := ChangeURLs("europe/croatia", 5018, 5018); len(got) != 0 {
		t.Errorf("expected no urls when already current, got %v", got)
	}
	if got := ChangeURLs("europe/croatia", 5019, 5018); len(got) != 0 {
		t.Errorf("expected no urls when ahead of remote, got %v", got)
	}
}

// A Geofabrik state file is a Java properties file, so its colons arrive
// backslash-escaped. Taken verbatim from
// https://download.geofabrik.de/north-america-updates/state.txt
func TestParseState(t *testing.T) {
	const raw = `# original OSM minutely replication sequence number 7435099
timestamp=2026-12-28T21\:21\:02Z
sequenceNumber=5018
`
	s, err := parseState(raw)
	if err != nil {
		t.Fatalf("parseState: %v", err)
	}
	if s.Sequence != 5018 {
		t.Errorf("Sequence = %d, want 5018", s.Sequence)
	}
	want := time.Date(2026, 12, 28, 21, 21, 2, 0, time.UTC)
	if !s.Timestamp.Equal(want) {
		t.Errorf("Timestamp = %v, want %v", s.Timestamp, want)
	}
}

// A state file with no sequence must be an error rather than sequence 0 --
// which would otherwise be read as "we have nothing" and fetch every diff
// Geofabrik has ever published.
func TestParseStateRejectsMissingSequence(t *testing.T) {
	if _, err := parseState("timestamp=2026-12-28T21\\:21\\:02Z\n"); err == nil {
		t.Error("expected an error when sequenceNumber is absent")
	}
}

// A bad timestamp must not fail the parse: the sequence is what decides what
// to fetch, and the timestamp is only there to answer "how stale is this".
func TestParseStateToleratesBadTimestamp(t *testing.T) {
	s, err := parseState("timestamp=not-a-date\nsequenceNumber=42\n")
	if err != nil {
		t.Fatalf("parseState: %v", err)
	}
	if s.Sequence != 42 {
		t.Errorf("Sequence = %d, want 42", s.Sequence)
	}
	if !s.Timestamp.IsZero() {
		t.Errorf("Timestamp = %v, want zero", s.Timestamp)
	}
}
