package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/MunifTanjim/argus/internal/clienttoken"
)

// NewDirectChanID returns "p" and 16 lowercase hex digits.
func NewDirectChanID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "p" + hex.EncodeToString(b[:]), nil
}

// ValidDirectChanID reports whether id is p followed by 16 lowercase hex digits.
func ValidDirectChanID(id string) bool {
	if len(id) != 17 || id[0] != 'p' {
		return false
	}
	for _, c := range id[1:] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// PresentToken admits chanID on out with token, which is written only after
// the target proved it holds the token's hash. The hash itself is never sent.
func PresentToken(ctx context.Context, out *Peer, token, nodeID, chanID string) error {
	var nonceRaw [32]byte
	if _, err := rand.Read(nonceRaw[:]); err != nil {
		return err
	}
	nonce := base64.StdEncoding.EncodeToString(nonceRaw[:])
	hash := clienttoken.HashToken(token)
	tag, err := P2PTag(hash, nonce)
	if err != nil {
		return err
	}
	want, err := P2PMAC(hash, nodeID, chanID, nonce)
	if err != nil {
		return err
	}
	var chal TokenChallengeResult
	if err := out.CallContext(ctx, MethodTokenChallenge, TokenChallengeParams{ChanID: chanID, Nonce: nonce, Tag: tag}, &chal); err != nil {
		return fmt.Errorf("token challenge: %w", err)
	}
	if !hmac.Equal([]byte(chal.MAC), []byte(want)) {
		return errors.New("node did not prove the token")
	}
	if err := out.CallContext(ctx, MethodTokenPresent, TokenPresentParams{ChanID: chanID, Token: token}, nil); err != nil {
		return fmt.Errorf("token present: %w", err)
	}
	return nil
}
