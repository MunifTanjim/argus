package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/sshconn"
)

// defaultSSHCommand is the remote command when P2POptions.SSHCommand is empty.
const defaultSSHCommand = "argus bridge"

// sshDial runs the remote command over ssh and returns its stdio.
var sshDial = sshconn.DialCommand

// sshTargetFor returns the p2p.ssh target configured for nd. A label several
// known nodes share is skipped with a warning.
func (m *E2EClient) sshTargetFor(nd api.NodeDescriptor) (string, bool) {
	m.mu.Lock()
	targets := m.p2p.SSH
	shared := 0
	if nd.Label != "" {
		for _, st := range m.nodes {
			if st.hasDesc && strings.EqualFold(st.desc.Label, nd.Label) {
				shared++
			}
		}
	}
	m.mu.Unlock()
	v, byLabel, ok := configFor(targets, nd)
	if ok && byLabel != "" && shared > 1 {
		m.logChanged("ssh-label\x00"+byLabel, fmt.Sprintf("client: p2p.ssh %q matches the label of several nodes; skipping it", byLabel))
		return "", false
	}
	return v, ok
}

// trySSH dials nd over its configured ssh target and switches the node onto
// the new link from the relay or tcp. It returns the link, or nil when the
// node stays where it is. run is the node's upgrade run.
func (m *E2EClient) trySSH(nd api.NodeDescriptor, run *upgradeRun) *nodeChan {
	target, ok := m.sshTargetFor(nd)
	if !ok {
		return nil
	}
	nc, err := m.dialSSH(nd, target, run)
	if err != nil {
		m.logLink(nd.ID, api.ViaSSH, fmt.Sprintf("client: node %s ssh link unavailable: %v", nd.ID, err))
		m.recordFailure(nd.ID, api.ViaSSH, err)
		return nil
	}
	if err := m.switchLink(nd.ID, nc); err != nil {
		return nil
	}
	return nc
}

// dialSSH runs the bridge command on target and identifies the node over the
// node's local-socket protocol. SSH host keys authenticate the node; identify
// only checks it is the node expected. The link takes over the identity key
// of the relay link it replaces. The node is not switched onto it. A run the
// node's loss ended gets no link to replace.
func (m *E2EClient) dialSSH(nd api.NodeDescriptor, target string, run *upgradeRun) (_ *nodeChan, err error) {
	dest, port, err := sshconn.ParseSSHTarget(target)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	cmd := strings.Fields(m.p2p.SSHCommand)
	cur := m.upgradeLinkLocked(nd.ID, run)
	m.mu.Unlock()
	if cur == nil || (cur.via != api.ViaGateway && cur.via != api.ViaTCP) {
		return nil, errors.New("node is not on the relay or tcp")
	}
	if len(cmd) == 0 {
		cmd = strings.Fields(defaultSSHCommand)
	}
	conn, err := sshDial(dest, port, cmd, slog.Default())
	if err != nil {
		return nil, fmt.Errorf("ssh to %s: %w", dest, err)
	}
	nc := newNodeChan(nd, true, cur.identityPub, nil)
	nc.replaces = cur
	peer := api.NewPeer(conn, api.PeerOptions{
		OnNotify:                  func(n api.Notification) { m.deliverNote(nc, n) },
		KeepaliveInterval:         p2pKeepaliveInterval,
		KeepaliveTimeout:          p2pKeepaliveTimeout,
		KeepaliveFailureThreshold: p2pKeepaliveFailures,
	})
	m.useDirectLink(nc, peer, "", api.ViaSSH)
	defer func() {
		if err != nil {
			nc.close()
		}
	}()
	ctx, cancel := context.WithTimeout(m.trustCtx, time.Duration(handshakeTimeoutNs.Load()))
	defer cancel()
	var res api.IdentifyResult
	if err := peer.CallContextWith(ctx, api.MethodNodeIdentify, identifyParams, &res, api.CallHooks{Inline: inlineHook(identifyInline(nc))}); err != nil {
		return nil, sshconn.Explain(conn, dest, fmt.Errorf("identify: %w", err))
	}
	if res.ID != nd.ID {
		return nil, fmt.Errorf("ssh target is node %q, not %q", res.ID, nd.ID)
	}
	if !m.plaintext && res.IdentityPubKey != nd.IdentityPubKey {
		return nil, errors.New("ssh target's identity key does not match the roster")
	}
	// No gateway on this link: the node's declaration alone decides CBOR.
	peer.SetRemoteCBOR(res.Capabilities.CBOR)
	m.noteIdentify(nc, res)
	return nc, nil
}

// callSSH is callChan on an SSH link: plain JSON-RPC on the node's local-socket
// protocol. A call fails at once when the link closes. The caller counts it.
func (m *E2EClient) callSSH(nc *nodeChan, method string, params, out any, inline func(pendingReply), sent func(error)) error {
	ctx, cancel := context.WithTimeout(nc.linkCtx, callTimeoutFor(method))
	defer cancel()
	err := nc.out.CallContextWith(ctx, method, params, out, api.CallHooks{Inline: inlineHook(inline), Sent: sent})
	if err != nil && ctx.Err() != nil {
		select {
		case <-nc.done:
			return fmt.Errorf("client: link to node %q closed", nc.nodeID)
		default:
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errCallTimeout
		}
	}
	return err
}

// inlineHook adapts inline, when set, to api.Peer's inline reply hook.
func inlineHook(inline func(pendingReply)) func(api.Encoding, json.RawMessage, *api.RPCError) {
	if inline == nil {
		return nil
	}
	return func(enc api.Encoding, result json.RawMessage, rpcErr *api.RPCError) {
		inline(pendingReply{result: result, rpcErr: rpcErr, enc: enc})
	}
}
