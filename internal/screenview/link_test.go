package screenview

import (
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
)

type plainClient struct{}

type viasClient struct{ vias map[string]string }

func (c viasClient) NodeVias() map[string]string { return c.vias }

type linkedClient struct {
	viasClient
	id string
	ok bool
}

func (c linkedClient) LinkID(string) (string, bool) { return c.id, c.ok }

func TestDirect(t *testing.T) {
	for _, c := range []struct {
		name   string
		client any
		node   string
		want   bool
	}{
		{"no links: local socket", plainClient{}, "n1", true},
		{"nil links: local socket", viasClient{}, "n1", true},
		{"tcp", viasClient{map[string]string{"n1": api.ViaTCP}}, "n1", true},
		{"ssh", viasClient{map[string]string{"n1": api.ViaSSH}}, "n1", true},
		{"gateway", viasClient{map[string]string{"n1": api.ViaGateway}}, "n1", false},
		{"no link to the node", viasClient{map[string]string{"n2": api.ViaTCP}}, "n1", false},
		{"empty links", viasClient{map[string]string{}}, "n1", false},
		{"sole node", viasClient{map[string]string{"n1": api.ViaTCP}}, "", true},
		{"sole node on the gateway", viasClient{map[string]string{"n1": api.ViaGateway}}, "", false},
		{"no sole node", viasClient{map[string]string{"n1": api.ViaTCP, "n2": api.ViaTCP}}, "", false},
	} {
		if got := Direct(c.client, c.node); got != c.want {
			t.Errorf("%s: Direct = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLinkOf(t *testing.T) {
	tcp := viasClient{map[string]string{"n1": api.ViaTCP}}
	for _, c := range []struct {
		name   string
		client any
		direct bool
		id     string
	}{
		{"no identity", tcp, true, ""},
		{"identity", linkedClient{tcp, "7", true}, true, "7"},
		{"no link", linkedClient{tcp, "", false}, false, ""},
		{"gateway", linkedClient{viasClient{map[string]string{"n1": api.ViaGateway}}, "7", true}, false, ""},
		{"local socket", linkedClient{viasClient{}, "3", true}, true, "3"},
	} {
		direct, id := LinkOf(c.client, "n1")()
		if direct != c.direct || id != c.id {
			t.Errorf("%s: LinkOf = %v, %q; want %v, %q", c.name, direct, id, c.direct, c.id)
		}
	}
}
