package api

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"sort"
	"testing"
)

// terminalParamsFixture must match the same constant in
// app/test/e2e/e2e_cbor_test.dart, so Go and Dart agree on the bytes.
const terminalParamsFixture = "a2677465726d5f6964627431646461746143001bff"

func TestCBORTerminalParamsFixture(t *testing.T) {
	want, _ := hex.DecodeString(terminalParamsFixture)
	data := []byte{0x00, 0x1b, 0xff}
	for _, v := range []any{TerminalOutput{TermID: "t1", Data: data}, TerminalInputParams{TermID: "t1", Data: data}} {
		got, err := CBORMarshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%T = %x, want %s", v, got, terminalParamsFixture)
		}
	}
	var in TerminalInputParams
	if err := CBORUnmarshal(want, &in); err != nil {
		t.Fatal(err)
	}
	if in.TermID != "t1" || !bytes.Equal(in.Data, data) {
		t.Errorf("decoded %+v", in)
	}
}

func TestCBORMessageKeys(t *testing.T) {
	id := uint64(7)
	b, err := CBORMarshal(cborMessage{JSONRPC: "2.0", ID: &id, Method: "terminal.input",
		Route: &RouteHeader{ChanID: "c12"}, Body: []byte{1, 2}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := CBORUnmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"body", "id", "jsonrpc", "method", "route"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	route, ok := m["route"].(map[string]any)
	if !ok || len(route) != 1 || route["chan_id"] != "c12" {
		t.Fatalf("route = %#v", m["route"])
	}
	if body, _ := m["body"].([]byte); !bytes.Equal(body, []byte{1, 2}) {
		t.Fatalf("body = %#v", m["body"])
	}
}

func TestCBORDecodeLimits(t *testing.T) {
	var v any
	deep := append(bytes.Repeat([]byte{0x81}, 40), 0x00)
	if err := CBORUnmarshal(deep, &v); err == nil {
		t.Error("expected error for deeply nested input")
	}
	indef := []byte{0xbf, 0x61, 0x61, 0x01, 0xff}
	if err := CBORUnmarshal(indef, &v); err == nil {
		t.Error("expected error for indefinite-length map")
	}
	dup := []byte{0xa2, 0x61, 0x61, 0x01, 0x61, 0x61, 0x02}
	if err := CBORUnmarshal(dup, &v); err == nil {
		t.Error("expected error for duplicate map key")
	}
}

func TestCBORToJSONBytesAreBase64(t *testing.T) {
	b, err := CBORMarshal(map[string]any{"term_id": "t1", "data": []byte("hi")})
	if err != nil {
		t.Fatal(err)
	}
	j, err := CBORToJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(j, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"term_id": "t1", "data": "aGk="}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestFileUploadParamsCBORRoundTrip(t *testing.T) {
	data := []byte{0x89, 'P', 'N', 'G'}
	b, err := CBORMarshal(FileUploadParams{SessionID: "s1", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	ctx, rerr := WithCBORParams(context.Background(), MethodFileUpload, b)
	if rerr != nil {
		t.Fatal(rerr)
	}
	got, ok := CBORParams[FileUploadParams](ctx)
	if !ok {
		t.Fatal("no typed params")
	}
	if got.SessionID != "s1" || !bytes.Equal(got.Data, data) {
		t.Errorf("decoded %+v", got)
	}
}

// Absent params encode the same however they are spelled: omitted, never as
// JSON null, which JSON-RPC does not allow for params.
func TestEncodeParamsNilRawIsAbsent(t *testing.T) {
	for _, params := range []any{nil, json.RawMessage(nil), json.RawMessage{}} {
		enc, b, err := EncodeParams(MethodTerminalOutput, params, true)
		if err != nil || enc != EncodingJSON || b != nil {
			t.Fatalf("EncodeParams(%#v) = %v, %q, %v; want JSON, nil", params, enc, b, err)
		}
	}
}
