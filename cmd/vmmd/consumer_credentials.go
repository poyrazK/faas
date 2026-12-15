package main

import (
	"context"
	"fmt"
	"time"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

// consumerCredentialTTL is how long an opened consumer credential is reused
// (ADR-20261206150000 §3). Unlike edge header values, consumers rotate and
// remove theirs, so the bound is short.
const consumerCredentialTTL = time.Minute

var _ vmmdgrpc.ConsumerCredentialOpener = (*edgeHeaderSecretOpener)(nil)

// OpenConsumerCredential implements vmmdgrpc.ConsumerCredentialOpener over
// secretd. The app is the instance's, read from this node's live instance
// table, never from the request.
func (o *edgeHeaderSecretOpener) OpenConsumerCredential(ctx context.Context, instance, consumerID, name string) (string, error) {
	app, err := o.appOf(instance)
	if err != nil {
		return "", err
	}
	// The cache shares the edge values' map under a key no edge value has:
	// edge secret ids are UUIDs, never "consumer:...".
	key := edgeHeaderSecretKey{target: app, app: consumerID, id: "consumer:" + name}
	now := o.now()
	o.mu.Lock()
	entry, ok := o.cache[key]
	o.mu.Unlock()
	if ok && now.Before(entry.expires) {
		return entry.value, nil
	}
	ctx, cancel := context.WithTimeout(ctx, secretdOpenTimeout)
	defer cancel()
	resp, err := o.rpc.OpenConsumerCredential(ctx, &secretdpb.OpenConsumerCredentialRequest{AppId: app, ConsumerId: consumerID, Name: name})
	if err != nil {
		o.mu.Lock()
		delete(o.cache, key)
		o.mu.Unlock()
		return "", fmt.Errorf("secretd: %w", err)
	}
	o.mu.Lock()
	if len(o.cache) >= edgeHeaderSecretCacheMax {
		o.cache = map[edgeHeaderSecretKey]edgeHeaderSecretEntry{}
	}
	o.cache[key] = edgeHeaderSecretEntry{value: resp.GetValue(), expires: now.Add(consumerCredentialTTL)}
	o.mu.Unlock()
	return resp.GetValue(), nil
}
