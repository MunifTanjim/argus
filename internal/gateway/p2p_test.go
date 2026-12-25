package gateway

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/clienttoken"
)

var p2pCaps = api.NodeCapabilities{P2P: true}

func p2pServer(t *testing.T) (*Server, *clienttoken.Store, string) {
	t.Helper()
	store := clienttoken.New(t.TempDir())
	srv := NewServer(New(0), nil, func(tok string) bool { return tok == revokeMaster || store.Authorize(tok) })
	srv.SetClientTokens(store, revokeMaster)
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	return srv, store, "ws" + strings.TrimPrefix(hs.URL, "http") + "/client"
}

func tokenListOf(t *testing.T, ev any) []string {
	t.Helper()
	p, err := api.Decode[api.TokenListChangedParams](ev.(api.Notification).Params)
	if err != nil {
		t.Fatal(err)
	}
	return p.Hashes
}

func TestRelayOpenSendsChannelOpened(t *testing.T) {
	srv, store, url := p2pServer(t)
	_, tap := connectNodeCaps(t, srv, "n1", p2pCaps)
	dev, tok := pairClient(t, store, url)
	chanID := openFrom(t, dev, "n1")

	n := tap.await(t, "channel.opened", isNote(api.MethodChannelOpened)).(api.Notification)
	p, _ := api.Decode[api.ChannelOpenedParams](n.Params)
	if p.ChanID != chanID || p.TokenHash != clienttoken.HashToken(tok) || p.NodeID != "" {
		t.Fatalf("channel.opened = %+v", p)
	}
}

func TestChannelOpenedBeforeFirstFrame(t *testing.T) {
	srv, store, url := p2pServer(t)
	_, tap := connectNodeCaps(t, srv, "n1", p2pCaps)
	dev, _ := pairClient(t, store, url)
	chanID := openFrom(t, dev, "n1")
	if err := dev.SendRawFrame(api.EncodingCBOR, relayFrom(t, chanID, "x")); err != nil {
		t.Fatalf("send frame: %v", err)
	}
	ev := tap.await(t, "channel.opened or frame", func(ev any) bool {
		return isFrame(ev) || isNote(api.MethodChannelOpened)(ev)
	})
	if isFrame(ev) {
		t.Fatal("relayed frame arrived before channel.opened")
	}
}

func TestNodeOpenedChannelOpened(t *testing.T) {
	srv := NewServer(New(0), nil, nil)
	srv.SetClientTokens(clienttoken.New(t.TempDir()), revokeMaster)
	a, _, _, bID, _, bTap := func() (*api.Peer, *api.Peer, string, string, *nodeTap, *nodeTap) {
		a, aTap := connectNodeCaps(t, srv, "na", p2pCaps)
		b, bTap := connectNodeCaps(t, srv, "nb", p2pCaps)
		return a, b, "na", "nb", aTap, bTap
	}()
	chanID := openFrom(t, a, bID)

	n := bTap.await(t, "channel.opened", isNote(api.MethodChannelOpened)).(api.Notification)
	p, _ := api.Decode[api.ChannelOpenedParams](n.Params)
	if p.ChanID != chanID || p.NodeID != "na" || p.TokenHash != clienttoken.HashToken(revokeMaster) {
		t.Fatalf("channel.opened = %+v", p)
	}
}

func TestLegacyNodeGetsPeerOpened(t *testing.T) {
	srv, store, url := p2pServer(t)
	_, tap := connectNode(t, srv, "n1")
	a, _ := connectNode(t, srv, "n2")
	dev, _ := pairClient(t, store, url)

	openFrom(t, dev, "n1")
	chanID := openFrom(t, a, "n1")

	n := tap.await(t, "relay.peer_opened", isNote(api.MethodRelayPeerOpened)).(api.Notification)
	p, _ := api.Decode[api.RelayPeerOpenedParams](n.Params)
	if p.ChanID != chanID || p.FromNode != "n2" {
		t.Fatalf("relay.peer_opened = %+v", p)
	}
	for {
		select {
		case ev := <-tap.events:
			if m, ok := ev.(api.Notification); ok && (m.Method == api.MethodChannelOpened || m.Method == api.MethodTokenListChanged) {
				t.Fatalf("legacy node got %s", m.Method)
			}
		default:
			return
		}
	}
}

func TestTokenListOnIdentify(t *testing.T) {
	srv, store, url := p2pServer(t)
	_, tok := pairClient(t, store, url)
	dialClient(t, url, revokeMaster)
	_, tap := connectNodeCaps(t, srv, "n1", p2pCaps)

	hashes := tokenListOf(t, tap.await(t, "token.list.changed", isNote(api.MethodTokenListChanged)))
	if len(hashes) != 1 || hashes[0] != clienttoken.HashToken(tok) {
		t.Fatalf("hashes = %v, want only the paired token", hashes)
	}
}

func TestTokenListOnRemove(t *testing.T) {
	srv, store, url := p2pServer(t)
	_, tok := pairClient(t, store, url)
	_, tap := connectNodeCaps(t, srv, "n1", p2pCaps)
	tap.await(t, "initial list", isNote(api.MethodTokenListChanged))

	admin := dialClient(t, url, revokeMaster)
	if err := admin.Call(api.MethodClientsRemove, api.ClientRemoveParams{Token: clienttoken.HashToken(tok)}, nil); err != nil {
		t.Fatal(err)
	}
	if hashes := tokenListOf(t, tap.await(t, "list after remove", isNote(api.MethodTokenListChanged))); len(hashes) != 0 {
		t.Fatalf("hashes = %v, want empty", hashes)
	}
}

// TestTokenListOnOutOfBandRemove: a token file deleted outside clients.remove
// reaches the nodes once relay.open notices it.
func TestTokenListOnOutOfBandRemove(t *testing.T) {
	srv, store, url := p2pServer(t)
	dev, tok := pairClient(t, store, url)
	_, tap := connectNodeCaps(t, srv, "n1", p2pCaps)
	tap.await(t, "initial list", isNote(api.MethodTokenListChanged))
	waitTracked(t, srv, clienttoken.HashToken(tok))

	if err := store.Remove(clienttoken.HashToken(tok)); err != nil {
		t.Fatal(err)
	}
	_ = dev.Call(api.MethodRelayOpen, api.RelayOpenParams{NodeID: "n1"}, nil)
	if hashes := tokenListOf(t, tap.await(t, "list after removal", isNote(api.MethodTokenListChanged))); len(hashes) != 0 {
		t.Fatalf("hashes = %v, want empty", hashes)
	}
}

// TestTokenFileRemovalClosesAndPublishes: a token file deleted outside
// clients.remove closes that client's live connections and reaches the nodes
// without waiting for the client to call anything.
func TestTokenFileRemovalClosesAndPublishes(t *testing.T) {
	srv, store, url := p2pServer(t)
	watchTokens(t, srv)
	dev, tok := pairClient(t, store, url)
	admin := dialClient(t, url, revokeMaster)
	_, tap := connectNodeCaps(t, srv, "n1", p2pCaps)
	if h := tokenListOf(t, tap.await(t, "initial list", isNote(api.MethodTokenListChanged))); len(h) != 1 {
		t.Fatalf("initial hashes = %v, want the paired token", h)
	}
	waitTracked(t, srv, clienttoken.HashToken(tok))

	if err := os.Remove(filepath.Join(store.Dir(), clienttoken.HashToken(tok)+".json")); err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, dev, "client of a removed token file")
	if hashes := tokenListOf(t, tap.await(t, "list after removal", isNote(api.MethodTokenListChanged))); len(hashes) != 0 {
		t.Fatalf("hashes = %v, want empty", hashes)
	}
	if err := admin.Call(api.MethodPing, nil, nil); err != nil {
		t.Fatalf("admin connection closed by a token file removal: %v", err)
	}
}

// watchTokens runs the token watcher for the test and waits for it to stop at
// cleanup, so it never acts on the TempDir removal.
func watchTokens(t *testing.T, srv *Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done, err := srv.WatchClientTokens(ctx)
	if err != nil {
		cancel()
		t.Fatalf("watch: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

// awaitClosed fails unless the client connection closes.
func awaitClosed(t *testing.T, p *api.Peer, what string) {
	t.Helper()
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("%s stayed connected", what)
	}
}

// TestTokenDirRecreatedStaysWatched: after the token directory is deleted and
// re-created, a token file removed from the new directory still revokes.
func TestTokenDirRecreatedStaysWatched(t *testing.T) {
	srv, store, url := p2pServer(t)
	watched := make(chan error, 16)
	srv.rewatchTokens = func(watch func() error) error {
		err := watch()
		watched <- err
		return err
	}
	watchTokens(t, srv)
	dev, tok := pairClient(t, store, url)
	waitTracked(t, srv, clienttoken.HashToken(tok))

	if err := os.RemoveAll(store.Dir()); err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, dev, "client of a deleted token directory")
	if err := <-watched; err != nil {
		t.Fatalf("re-watch: %v", err)
	}
	assertRewatched(t, srv, store, url)
}

// TestTokenDirRewatchRetries: a failed re-watch of the token directory is
// retried until it succeeds.
func TestTokenDirRewatchRetries(t *testing.T) {
	srv, store, url := p2pServer(t)
	srv.tokenWatchRetry = time.Millisecond
	var failing atomic.Bool
	failing.Store(true)
	watched := make(chan error, 16)
	srv.rewatchTokens = func(watch func() error) error {
		err := errors.New("injected")
		if !failing.Load() {
			err = watch()
		}
		select {
		case watched <- err:
		default:
		}
		return err
	}
	watchTokens(t, srv)
	dev, tok := pairClient(t, store, url)
	waitTracked(t, srv, clienttoken.HashToken(tok))

	if err := os.RemoveAll(store.Dir()); err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, dev, "client of a deleted token directory")
	if err := <-watched; err == nil {
		t.Fatal("first re-watch succeeded despite the injected failure")
	}
	failing.Store(false)
	for err := errors.New("pending"); err != nil; {
		select {
		case err = <-watched:
		case <-time.After(5 * time.Second):
			t.Fatal("a failed re-watch was never retried")
		}
	}
	assertRewatched(t, srv, store, url)
}

// assertRewatched pairs a client, removes its token file, and expects the
// watcher to close it.
func assertRewatched(t *testing.T, srv *Server, store *clienttoken.Store, url string) {
	t.Helper()
	dev, tok := pairClient(t, store, url)
	waitTracked(t, srv, clienttoken.HashToken(tok))
	if err := os.Remove(filepath.Join(store.Dir(), clienttoken.HashToken(tok)+".json")); err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, dev, "client of a token removed from the re-created directory")
}

func TestTokenListOnPairPromotion(t *testing.T) {
	srv, store, url := p2pServer(t)
	_, tap := connectNodeCaps(t, srv, "n1", p2pCaps)
	if h := tokenListOf(t, tap.await(t, "initial list", isNote(api.MethodTokenListChanged))); len(h) != 0 {
		t.Fatalf("initial hashes = %v", h)
	}
	_, tok := pairClient(t, store, url)
	hashes := tokenListOf(t, tap.await(t, "list after pairing", isNote(api.MethodTokenListChanged)))
	if len(hashes) != 1 || hashes[0] != clienttoken.HashToken(tok) {
		t.Fatalf("hashes = %v", hashes)
	}
}

func TestServerInfoDeclaresP2P(t *testing.T) {
	s := NewServer(New(0), nil, nil)
	res, err := s.clientSrv.DispatchFunc()(context.Background(), api.MethodServerInfo, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c := res.(api.ServerInfo).Capabilities; c == nil || !c.P2P {
		t.Fatalf("capabilities = %+v, want P2P", c)
	}
}

func TestTokenListNotMissedWhenIdentifyInterleaves(t *testing.T) {
	srv, store, url := p2pServer(t)
	_, tok := pairClient(t, store, url)
	_, tapA := connectNodeCaps(t, srv, "na", p2pCaps)
	tapA.await(t, "initial list", isNote(api.MethodTokenListChanged))

	if err := store.Remove(clienttoken.HashToken(tok)); err != nil {
		t.Fatal(err)
	}
	_, tapB := connectNodeCaps(t, srv, "nb", p2pCaps) // identifies between the store change and the publish
	tapB.await(t, "identify list", isNote(api.MethodTokenListChanged))
	srv.PublishTokenList()

	if h := tokenListOf(t, tapA.await(t, "list after removal", isNote(api.MethodTokenListChanged))); len(h) != 0 {
		t.Fatalf("hashes = %v, want empty", h)
	}
}
