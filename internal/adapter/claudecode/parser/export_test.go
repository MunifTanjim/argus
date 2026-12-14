package parser

// Exports for testing
var ParseTimestamp = parseTimestamp

// ScanSessionPreview wraps scanSessionMetadata to match the old (preview, turnCount)
// signature used by external preview tests.
func ScanSessionPreview(path string) (string, int) {
	m := scanSessionMetadata(path)
	return m.firstMsg, m.turnCount
}

// IsNarration exposes isNarration for tests.
var IsNarration = isNarration

// Classify returns the first message ClassifyAll finds in e.
func Classify(e Entry) (ClassifiedMsg, bool) {
	ms := ClassifyAll(e)
	if len(ms) == 0 {
		return nil, false
	}
	return ms[0], true
}
