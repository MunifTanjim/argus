package simtest

import (
	"encoding/json"
	"testing"
)

func TestAckReplyHomeRule(t *testing.T) {
	f := newFake()
	f.SetShadowed(true)
	for _, c := range []struct {
		body string
		ok   bool
	}{
		{`{"button":"home","ack":1}`, true},
		{`{"button":"home","page":12,"ack":1}`, true},
		{`{"button":"home","usage":"x","ack":1}`, true},
		{`{"button":"home","page":12,"usage":64,"ack":1}`, false},
		{`{"button":"home","page":"a","usage":"b","ack":1}`, false},
		{`{"button":"lock","ack":1}`, false},
	} {
		reply := f.ackReply("U1", append([]byte{0x04}, c.body...))
		if len(reply) < 2 || reply[0] != 0x84 {
			t.Fatalf("%s: reply %q", c.body, reply)
		}
		var r struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal(reply[1:], &r); err != nil || r.OK != c.ok {
			t.Errorf("%s: reply %s, want ok %v", c.body, reply[1:], c.ok)
		}
	}
}
