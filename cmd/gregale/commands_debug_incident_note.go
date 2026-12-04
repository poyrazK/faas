package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const debugIncidentNoteSchema = "gregale.debug.incident-note/v1"
const debugIncidentNotePrefix = debugVerificationInvestigationPrefix + "note-"

var errDebugFollowUpCompleted = errors.New("the follow-up is already completed")

const debugIncidentNoteKindHelp = "hypothesis, test_result, or next_step"
const debugIncidentNoteVerificationHelp = "link a saved verification by SHA-256"
const debugIncidentNoteSourceHelp = "link a saved evidence source JSON object"
const debugIncidentNoteForFollowUpHelp = "link a test result to this follow-up and keep the step open"
const debugIncidentNoteCompletesHelp = "close the next-step note with this ID using a test result"
const debugIncidentNoteFromResultHelp = "reuse a saved progress result and its evidence (requires --completes)"
const debugIncidentNoteReopensHelp = "reopen the follow-up closed by this completion note ID"

type debugIncidentNote struct {
	SchemaVersion      string                           `json:"schema_version"`
	IncidentSHA256     string                           `json:"incident_sha256"`
	RecordedAt         time.Time                        `json:"recorded_at"`
	TransitionAt       *time.Time                       `json:"transition_at,omitempty"`
	Kind               string                           `json:"kind"`
	Text               string                           `json:"text"`
	VerificationSHA256 string                           `json:"verification_sha256,omitempty"`
	Source             *debugVerificationEvidenceSource `json:"source,omitempty"`
	ForFollowUp        string                           `json:"for_follow_up,omitempty"`
	Completes          string                           `json:"completes,omitempty"`
	FromResult         string                           `json:"from_result,omitempty"`
	Reopens            string                           `json:"reopens,omitempty"`
}

func (note debugIncidentNote) followUpTarget() string {
	if note.Completes != "" {
		return note.Completes
	}
	return note.ForFollowUp
}

func (note *debugIncidentNote) reuseResult(result debugIncidentNote) {
	note.Text = result.Text
	note.VerificationSHA256 = result.VerificationSHA256
	note.Source = result.Source
}

func (note debugIncidentNote) transitionTime() time.Time {
	if note.TransitionAt != nil {
		return *note.TransitionAt
	}
	return note.RecordedAt
}

func (note *debugIncidentNote) orderAfter(previous debugIncidentNote) {
	// Causal order can cross clocks. Shift windows use the local recording time.
	if at := previous.transitionTime(); !note.transitionTime().After(at) {
		next := at.Add(time.Nanosecond)
		note.TransitionAt = &next
	}
}

type debugHandoffNote struct {
	debugIncidentNote
	NoteID              string                           `json:"note_id"`
	Verification        *debugVerificationEvidenceSource `json:"verification,omitempty"`
	VerificationCommand string                           `json:"verification_command,omitempty"`
	EvidenceCommand     string                           `json:"evidence_command,omitempty"`
	EvidenceUnavailable string                           `json:"evidence_unavailable,omitempty"`
	followUpStep        string
	reopenedFollowUpID  string
	reopening           *debugHandoffNote
}

func (note *debugHandoffNote) setCommands(selector, path string) {
	if note.Verification != nil {
		note.VerificationCommand = note.Verification.reopenCommand(selector, path)
	}
	if note.Source != nil && note.EvidenceUnavailable == "" {
		note.EvidenceCommand = note.Source.reopenCommand(selector, path)
	}
}

func incidentNoteKindLabel(kind string) string {
	switch kind {
	case "hypothesis":
		return "Hypothesis"
	case "test_result":
		return "Test result"
	case "next_step":
		return "Next step"
	case "reopen":
		return "Reopening"
	default:
		return ""
	}
}

func cmdDebugIncidentNote(args []string) int {
	fs := newFlagSet("debug incidents note", flag.ContinueOnError)
	directory := fs.String("incident-dir", "", "private directory containing the saved incident")
	kind := fs.String("kind", "", debugIncidentNoteKindHelp)
	text := fs.String("text", "", "note text")
	pin := fs.String("verification-sha256", "", debugIncidentNoteVerificationHelp)
	sourceJSON := fs.String("source", "", debugIncidentNoteSourceHelp)
	forFollowUp := fs.String("for-follow-up", "", debugIncidentNoteForFollowUpHelp)
	completes := fs.String("completes", "", debugIncidentNoteCompletesHelp)
	fromResult := fs.String("from-result", "", debugIncidentNoteFromResultHelp)
	reopens := fs.String("reopens", "", debugIncidentNoteReopensHelp)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	note := debugIncidentNote{SchemaVersion: debugIncidentNoteSchema, Kind: *kind, Text: *text}
	var textSet, pinSet, sourceSet, forFollowUpSet, completesSet, fromResultSet, reopensSet bool
	fs.Visit(func(f *flag.Flag) {
		textSet = textSet || f.Name == "text"
		pinSet = pinSet || f.Name == "verification-sha256"
		sourceSet = sourceSet || f.Name == "source"
		forFollowUpSet = forFollowUpSet || f.Name == "for-follow-up"
		completesSet = completesSet || f.Name == "completes"
		fromResultSet = fromResultSet || f.Name == "from-result"
		reopensSet = reopensSet || f.Name == "reopens"
	})
	if fs.NArg() != 0 || *directory == "" {
		return printErr("Invalid incident note options", errors.New("pass --incident-dir DIR and supply a note or saved result"))
	}
	if reopensSet {
		if forFollowUpSet || completesSet || fromResultSet {
			return printErr("Invalid incident note options", errors.New("--reopens cannot be used with --for-follow-up, --completes, or --from-result"))
		}
		if note.Kind != "" && note.Kind != "reopen" {
			return printErr("Invalid incident note options", errors.New("--reopens records a reopening. Omit --kind or use --kind reopen"))
		}
		if strings.TrimSpace(note.Text) == "" || !utf8.ValidString(note.Text) {
			return printErr("Invalid incident note options", errors.New("--reopens requires non-empty --text with the reason"))
		}
		completionID, err := normalizeDebugIncidentSHA256(*reopens, "--reopens")
		if err != nil {
			return printErr("Invalid completion note ID", err)
		}
		note.Kind, note.Reopens = "reopen", completionID
	} else if note.Kind == "reopen" {
		return printErr("Invalid incident note options", errors.New("--kind reopen requires --reopens"))
	}
	if !fromResultSet && (incidentNoteKindLabel(note.Kind) == "" || strings.TrimSpace(note.Text) == "" || !utf8.ValidString(note.Text)) {
		return printErr("Invalid incident note options", errors.New("pass --incident-dir DIR, --kind hypothesis|test_result|next_step, and non-empty --text"))
	}
	if forFollowUpSet && completesSet {
		return printErr("Invalid incident note options", errors.New("choose either --for-follow-up or --completes"))
	}
	if fromResultSet {
		if !completesSet {
			return printErr("Invalid incident note options", errors.New("--from-result requires --completes"))
		}
		if textSet || pinSet || sourceSet {
			return printErr("Invalid incident note options", errors.New("--from-result supplies the text and evidence. Omit --text, --verification-sha256, and --source"))
		}
		resultID, err := normalizeDebugIncidentSHA256(*fromResult, "--from-result")
		if err != nil {
			return printErr("Invalid progress result ID", err)
		}
		note.FromResult = resultID
		if note.Kind == "" {
			note.Kind = "test_result"
		}
	}
	if forFollowUpSet || completesSet {
		flagName, value, target := "--for-follow-up", *forFollowUp, &note.ForFollowUp
		if completesSet {
			flagName, value, target = "--completes", *completes, &note.Completes
		}
		if note.Kind != "test_result" {
			return printErr("Invalid incident note options", fmt.Errorf("%s requires --kind test_result", flagName))
		}
		noteID, err := normalizeDebugIncidentSHA256(value, flagName)
		if err != nil {
			return printErr("Invalid follow-up ID", err)
		}
		*target = noteID
	}
	if pinSet {
		sha, err := normalizeDebugIncidentSHA256(*pin, "--verification-sha256")
		if err != nil {
			return printErr("Invalid verification fingerprint", err)
		}
		note.VerificationSHA256 = sha
	}
	if sourceSet {
		source, err := parseDebugEvidenceSource(*sourceJSON)
		if err != nil {
			return printErr("Invalid note evidence source", err)
		}
		source.SHA256 = strings.ToLower(source.SHA256)
		note.Source = &source
	}
	path, err := filepath.Abs(*directory)
	if err != nil {
		return printErr("Could not resolve the incident directory", err)
	}
	dir, err := openDebugIncidentDirectory(path, false)
	if err != nil {
		return printErr("Could not open the incident directory", err)
	}
	defer func() { _ = dir.root.Close() }()
	captures, _, err := dir.captureHistory()
	if err != nil {
		return printErr("Could not read the saved incident", err)
	}
	original := debugOriginalIncident(captures)
	note.IncidentSHA256 = original.incidentDigest
	if pinSet {
		names, err := dir.reportNames()
		if err != nil {
			return printErr("Could not read verification history", err)
		}
		sha := note.VerificationSHA256
		match := readDebugPinnedVerifications(captures, names, dir.readArtifact, sha)[sha]
		if err := match.selectionError("verification", sha); err != nil {
			return printErr("Could not link the note to the verification", err)
		}
	}
	if sourceSet {
		if err := verifyDebugIncidentNoteEvidence(*note.Source, dir.readEvidence); err != nil {
			return printErr("Could not link the note to saved evidence", err)
		}
	}
	receipt, err := dir.appendNote(note)
	if err != nil {
		switch {
		case note.Reopens != "":
			return printErr("Could not reopen the follow-up", err)
		case note.FromResult != "":
			return printErr("Could not complete the follow-up from the saved result", err)
		case note.Completes != "":
			return printErr("Could not complete the follow-up", err)
		case note.ForFollowUp != "":
			return printErr("Could not link the test result to the follow-up", err)
		default:
			return printErr("Could not save the incident note", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	message := fmt.Sprintf("Saved %s to %q.\n", strings.ToLower(incidentNoteKindLabel(note.Kind)), receipt.SavedArtifact)
	if note.Kind == "next_step" {
		message += "Follow-up ID  " + receipt.NoteID + "\n"
	} else if note.Completes != "" {
		message += "Completed follow-up  " + note.Completes + "\n"
		if note.FromResult != "" {
			message += "Used saved result  " + note.FromResult + "\n"
		}
	} else if note.ForFollowUp != "" {
		message += "Linked result to follow-up  " + note.ForFollowUp + "\n"
	} else if note.Reopens != "" {
		message += "Reopened follow-up from completion  " + note.Reopens + "\n"
	}
	if _, err := fmt.Fprint(osStdout, message); err != nil {
		return printErr("Could not write the incident note receipt", err)
	}
	return 0
}

type debugIncidentNoteReceipt struct {
	debugIncidentNote
	SavedArtifact string `json:"saved_artifact"`
	NoteID        string `json:"note_id"`
}

func (d *debugIncidentDirectory) appendNote(note debugIncidentNote) (debugIncidentNoteReceipt, error) {
	return d.appendNoteWithFollowUpCheck(note, false)
}

func (d *debugIncidentDirectory) appendNoteWithFollowUpCheck(note debugIncidentNote, requireOpen bool) (debugIncidentNoteReceipt, error) {
	lock, err := d.lockArtifacts(syscall.LOCK_EX)
	if err != nil {
		return debugIncidentNoteReceipt{}, err
	}
	defer func() { _ = lock.Close() }()
	note.RecordedAt = time.Now().UTC()
	if note.Reopens != "" || note.followUpTarget() != "" {
		// Read follow-up state and publish its transition under the same lock.
		original, err := d.readBundleReview(debugIncidentBundleName)
		if err != nil {
			return debugIncidentNoteReceipt{}, err
		}
		if !note.belongsTo(original) {
			return debugIncidentNoteReceipt{}, errors.New("the original incident capture changed")
		}
		switch {
		case note.Reopens != "":
			err = d.prepareFollowUpReopening(original, &note)
		case note.Completes != "":
			err = d.prepareFollowUpCompletion(original, &note)
		default:
			err = d.validateDebugFollowUpTarget(original, note.ForFollowUp, requireOpen)
		}
		if err != nil {
			return debugIncidentNoteReceipt{}, err
		}
	}
	data, err := json.Marshal(note)
	if err != nil {
		return debugIncidentNoteReceipt{}, err
	}
	name := debugIncidentArtifactName(debugIncidentNotePrefix)
	if len(data)+1 > debugIncidentArtifactLimit(name) {
		return debugIncidentNoteReceipt{}, errors.New("the note exceeds the incident artifact size limit")
	}
	data = append(data, '\n')
	if err := writeNewDebugArtifact(d.root, name, data); err != nil {
		return debugIncidentNoteReceipt{}, err
	}
	return debugIncidentNoteReceipt{
		debugIncidentNote: note, SavedArtifact: filepath.Join(d.path, name), NoteID: debugVerificationIncidentDigest(data),
	}, nil
}

func (d *debugIncidentDirectory) validateDebugFollowUpTarget(incident debugBundleReview, noteID string, requireOpen bool) error {
	notes, err := d.readNotes(incident)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(notes, func(note debugHandoffNote) bool { return note.NoteID == noteID })
	if index < 0 {
		return fmt.Errorf("no next-step note with ID %s in this incident", noteID)
	}
	if notes[index].Kind != "next_step" {
		return errors.New("the selected note is not a next step")
	}
	if requireOpen && debugFollowUpStates(notes)[noteID].completed() {
		return errDebugFollowUpCompleted
	}
	return nil
}

func (d *debugIncidentDirectory) prepareFollowUpCompletion(incident debugBundleReview, note *debugIncidentNote) error {
	notes, err := d.readNotes(incident)
	if err != nil {
		return err
	}
	if note.FromResult != "" {
		index := slices.IndexFunc(notes, func(saved debugHandoffNote) bool {
			return saved.NoteID == note.FromResult && saved.ForFollowUp == note.Completes
		})
		if index < 0 {
			return fmt.Errorf("no saved progress result %s for follow-up %s in this incident", note.FromResult, note.Completes)
		}
		note.reuseResult(notes[index].debugIncidentNote)
		note.orderAfter(notes[index].debugIncidentNote)
	} else {
		index := slices.IndexFunc(notes, func(saved debugHandoffNote) bool {
			return saved.NoteID == note.Completes
		})
		if index < 0 {
			return fmt.Errorf("no next-step note with ID %s in this incident", note.Completes)
		}
		if notes[index].Kind != "next_step" {
			return errors.New("the selected note is not a next step")
		}
		note.orderAfter(notes[index].debugIncidentNote)
	}
	state := debugFollowUpStates(notes)[note.Completes]
	if state.completed() {
		return errDebugFollowUpCompleted
	}
	if state.reopening != nil {
		note.orderAfter(state.completion.debugIncidentNote)
		note.orderAfter(state.reopening.debugIncidentNote)
	}
	return nil
}

func (d *debugIncidentDirectory) prepareFollowUpReopening(incident debugBundleReview, note *debugIncidentNote) error {
	completionID := note.Reopens
	notes, err := d.readNotes(incident)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(notes, func(note debugHandoffNote) bool {
		return note.NoteID == completionID && note.Completes != ""
	})
	if index < 0 {
		return fmt.Errorf("no saved follow-up completion with ID %s in this incident", completionID)
	}
	state := debugFollowUpStates(notes)[notes[index].Completes]
	if state.completion.NoteID != completionID {
		return fmt.Errorf("this follow-up has a newer completion with ID %s", state.completion.NoteID)
	}
	if !state.completed() {
		return errors.New("the follow-up is already open")
	}
	note.orderAfter(state.completion.debugIncidentNote)
	return nil
}

func debugOriginalIncident(captures []debugIncidentCapture) debugBundleReview {
	for _, capture := range captures {
		if capture.name == debugIncidentBundleName {
			return capture.review
		}
	}
	return debugBundleReview{}
}

func (note debugIncidentNote) belongsTo(incident debugBundleReview) bool {
	// Older exact-request bundles did not supply a fingerprint when saving notes.
	if note.IncidentSHA256 == "" {
		return incident.BundleSchema == debugIncidentBundleSchema
	}
	return note.IncidentSHA256 == incident.incidentDigest
}

func verifyDebugIncidentNoteEvidence(source debugVerificationEvidenceSource, read func(string) ([]byte, error)) error {
	tokens, err := debugEvidencePointerTokens(source.JSONPointer)
	if err != nil {
		return err
	}
	data, err := read(source.Artifact)
	if err != nil {
		return err
	}
	if !strings.EqualFold(debugVerificationIncidentDigest(data), source.SHA256) {
		return fmt.Errorf("fingerprint mismatch for %q", source.Artifact)
	}
	_, err = selectDebugEvidenceValue(data, source, tokens)
	return err
}

func decodeDebugIncidentNote(data []byte) (debugIncidentNote, error) {
	var note debugIncidentNote
	if err := json.Unmarshal(data, &note); err != nil {
		return note, err
	}
	if note.SchemaVersion != debugIncidentNoteSchema || note.RecordedAt.IsZero() ||
		incidentNoteKindLabel(note.Kind) == "" || strings.TrimSpace(note.Text) == "" {
		return note, errors.New("invalid saved incident note")
	}
	if note.VerificationSHA256 != "" {
		sha, err := normalizeDebugIncidentSHA256(note.VerificationSHA256, "verification_sha256")
		if err != nil {
			return note, err
		}
		note.VerificationSHA256 = sha
	}
	if note.ForFollowUp != "" && note.Completes != "" {
		return note, errors.New("a saved test result must use one follow-up link")
	}
	if target := note.followUpTarget(); target != "" {
		if note.Kind != "test_result" {
			return note, errors.New("a follow-up link requires a test result")
		}
		field := "for_follow_up"
		if note.Completes != "" {
			field = "completes"
		}
		noteID, err := normalizeDebugIncidentSHA256(target, field)
		if err != nil {
			return note, err
		}
		if note.Completes != "" {
			note.Completes = noteID
		} else {
			note.ForFollowUp = noteID
		}
	}
	if note.FromResult != "" {
		if note.Completes == "" {
			return note, errors.New("a saved result reference requires a follow-up completion")
		}
		resultID, err := normalizeDebugIncidentSHA256(note.FromResult, "from_result")
		if err != nil {
			return note, err
		}
		note.FromResult = resultID
	}
	if note.Kind == "reopen" || note.Reopens != "" {
		if note.Kind != "reopen" || note.Reopens == "" {
			return note, errors.New("a follow-up reopening requires its original completion ID")
		}
		completionID, err := normalizeDebugIncidentSHA256(note.Reopens, "reopens")
		if err != nil {
			return note, err
		}
		note.Reopens = completionID
	}
	if note.TransitionAt != nil && ((note.Completes == "" && note.Reopens == "") || !note.TransitionAt.After(note.RecordedAt)) {
		return note, errors.New("invalid follow-up transition time")
	}
	if note.Source != nil {
		raw, _ := json.Marshal(note.Source)
		source, err := parseDebugEvidenceSource(string(raw))
		if err != nil {
			return note, err
		}
		note.Source = &source
	}
	return note, nil
}

func (d *debugIncidentDirectory) readNotes(incident debugBundleReview) ([]debugHandoffNote, error) {
	names, err := d.artifactNames(debugIncidentNotePrefix)
	if err != nil {
		return nil, err
	}
	return readDebugIncidentNotes(incident, names, d.readEvidence)
}

func readDebugIncidentNotes(incident debugBundleReview, names []string, read func(string) ([]byte, error)) ([]debugHandoffNote, error) {
	var notes []debugHandoffNote
	byID := make(map[string]int)
	for _, name := range names {
		if !strings.HasPrefix(name, debugIncidentNotePrefix) {
			continue
		}
		data, err := read(name)
		if err != nil {
			return nil, err
		}
		noteID := debugVerificationIncidentDigest(data)
		if _, exists := byID[noteID]; exists {
			continue
		}
		note, err := decodeDebugIncidentNote(data)
		if err != nil {
			return nil, fmt.Errorf("read note %q: %w", name, err)
		}
		if !note.belongsTo(incident) {
			return nil, fmt.Errorf("note %q belongs to a different incident", name)
		}
		byID[noteID] = len(notes)
		notes = append(notes, debugHandoffNote{debugIncidentNote: note, NoteID: noteID})
	}
	for i := range notes {
		note := &notes[i]
		target := note.followUpTarget()
		if note.Reopens != "" {
			completion, found := byID[note.Reopens]
			if !found || notes[completion].Completes == "" {
				return nil, fmt.Errorf("reopening %s needs its original completion note %s", note.NoteID, note.Reopens)
			}
			target = notes[completion].Completes
			note.reopenedFollowUpID = target
		}
		if target == "" {
			continue
		}
		step, found := byID[target]
		if !found || notes[step].Kind != "next_step" {
			return nil, fmt.Errorf("test result %s needs its original next-step note %s", note.NoteID, target)
		}
		note.followUpStep = notes[step].Text
		if note.FromResult != "" {
			result, found := byID[note.FromResult]
			if !found || notes[result].ForFollowUp != target {
				return nil, fmt.Errorf("completion %s needs progress result %s for follow-up %s", note.NoteID, note.FromResult, target)
			}
			note.reuseResult(notes[result].debugIncidentNote)
		}
	}
	slices.SortStableFunc(notes, func(a, b debugHandoffNote) int { return b.RecordedAt.Compare(a.RecordedAt) })
	return notes, nil
}

func readDebugHandoffNotes(incident debugBundleReview, reports, evidence []string, checks []debugHandoffCheck, read func(string) ([]byte, error)) ([]debugHandoffNote, error) {
	notes, err := readDebugIncidentNotes(incident, evidence, read)
	if err != nil {
		return nil, err
	}
	for i := range notes {
		note := &notes[i]
		if note.VerificationSHA256 != "" {
			for j, check := range checks {
				if check.artifactFingerprint == note.VerificationSHA256 {
					note.Verification = &debugVerificationEvidenceSource{
						debugVerificationArtifact: debugVerificationArtifact{Artifact: reports[j], SHA256: note.VerificationSHA256},
						Kind:                      "verification_report",
					}
					break
				}
			}
		}
		if source := note.Source; source != nil {
			resolved, err := resolveDebugNoteEvidence(*source, reports, evidence, read)
			if err != nil {
				note.EvidenceUnavailable = err.Error()
			} else {
				note.Source = &resolved
			}
		}
	}
	return notes, nil
}

func resolveDebugNoteEvidence(source debugVerificationEvidenceSource, reports, evidence []string, read func(string) ([]byte, error)) (debugVerificationEvidenceSource, error) {
	err := verifyDebugIncidentNoteEvidence(source, read)
	if err == nil {
		return source, nil
	}
	// A merge can keep an identical artifact under the destination's filename.
	candidates := evidence
	if source.Kind == "verification_report" {
		candidates = reports
	}
	alias := source
	for _, name := range candidates {
		if name == source.Artifact || strings.HasPrefix(name, debugIncidentNotePrefix) {
			continue
		}
		alias.Artifact = name
		if verifyDebugIncidentNoteEvidence(alias, read) == nil {
			return alias, nil
		}
	}
	return source, err
}

type debugFollowUpState struct {
	completion *debugHandoffNote
	reopening  *debugHandoffNote
}

func debugFollowUpNotesBefore(notes []debugHandoffNote, until *time.Time) []debugHandoffNote {
	if until == nil {
		return notes
	}
	// Saved notes are ordered newest first.
	start := sort.Search(len(notes), func(i int) bool { return notes[i].RecordedAt.Before(*until) })
	return notes[start:]
}

func (state debugFollowUpState) completed() bool {
	return state.completion != nil && state.reopening == nil
}

func debugFollowUpStates(notes []debugHandoffNote) map[string]debugFollowUpState {
	reopenings := make(map[string]*debugHandoffNote)
	for i := range notes {
		note := &notes[i]
		previous := reopenings[note.Reopens]
		if note.Reopens != "" && (previous == nil || note.transitionTime().After(previous.transitionTime())) {
			reopenings[note.Reopens] = note
		}
	}
	states := make(map[string]debugFollowUpState)
	// A reopening retires the exact completion it names. Prefer a completion
	// that was never reopened, even when an older archive's clocks disagree.
	for i := range notes {
		note := &notes[i]
		if note.Completes == "" {
			continue
		}
		state := states[note.Completes]
		reopening := reopenings[note.NoteID]
		sameState := (state.reopening == nil) == (reopening == nil)
		if state.completion == nil || (state.reopening != nil && reopening == nil) ||
			(sameState && note.transitionTime().After(state.completion.transitionTime())) {
			states[note.Completes] = debugFollowUpState{completion: note, reopening: reopening}
		}
	}
	return states
}

func openDebugFollowUps(notes []debugHandoffNote) []debugHandoffNote {
	states := debugFollowUpStates(notes)
	var open []debugHandoffNote
	for _, note := range notes {
		state := states[note.NoteID]
		if note.Kind == "next_step" && !state.completed() {
			note.reopening = state.reopening
			open = append(open, note)
		}
	}
	return open
}

func renderDebugHandoffFollowUps(out io.Writer, notes []debugHandoffNote) {
	if len(notes) == 0 {
		return
	}
	_, _ = fmt.Fprint(out, "\n## Open follow-ups\n\n")
	for _, note := range notes {
		_, _ = fmt.Fprintf(out, "- %s\n  ID `%s`\n", debugHandoffText(note.Text), note.NoteID)
		if note.reopening != nil {
			_, _ = fmt.Fprintln(out, "  Reopened: "+debugHandoffText(note.reopening.Text))
		}
		renderDebugHandoffNoteLinks(out, note)
	}
}

func renderDebugHandoffNotes(out io.Writer, notes []debugHandoffNote) {
	if len(notes) == 0 {
		return
	}
	const recentNotes = 3
	_, _ = fmt.Fprint(out, "\n## Investigation notes\n\n")
	for _, note := range notes[:min(len(notes), recentNotes)] {
		_, _ = fmt.Fprintf(out, "- **%s** · %s · %s\n", incidentNoteKindLabel(note.Kind),
			note.RecordedAt.Format(time.RFC3339), debugHandoffText(note.Text))
		if note.Completes != "" {
			_, _ = fmt.Fprintln(out, "  Completed follow-up "+debugHandoffText(note.followUpStep))
		} else if note.ForFollowUp != "" {
			_, _ = fmt.Fprintln(out, "  Progress on follow-up "+debugHandoffText(note.followUpStep))
		} else if note.Reopens != "" {
			_, _ = fmt.Fprintln(out, "  Reopened follow-up "+debugHandoffText(note.followUpStep))
		}
		renderDebugHandoffNoteLinks(out, note)
	}
	if older := len(notes) - recentNotes; older > 0 {
		_, _ = fmt.Fprintf(out, "\n%d earlier note%s in the JSON handoff.\n", older, pluralOne(older))
	}
}

func renderDebugHandoffNoteLinks(out io.Writer, note debugHandoffNote) {
	if note.VerificationCommand != "" {
		_, _ = fmt.Fprintln(out, "  **Open verification** "+debugHandoffEvidenceCommand(note.VerificationCommand))
	} else if note.VerificationSHA256 != "" {
		_, _ = fmt.Fprintln(out, "  Verification unavailable.")
	}
	if note.EvidenceCommand != "" {
		_, _ = fmt.Fprintln(out, "  **Open saved evidence** "+debugHandoffEvidenceCommand(note.EvidenceCommand))
	} else if note.EvidenceUnavailable != "" {
		_, _ = fmt.Fprintln(out, "  Saved evidence unavailable.")
	}
}
