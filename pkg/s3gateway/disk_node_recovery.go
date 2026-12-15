package s3gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

func (h *DiskHandler) recovery(w *replicaResponse, r *http.Request, payload, id string) {
	w.Header().Set("Cache-Control", "no-store")
	q := operationQuery(r.URL.Query())
	operation := q.Get(objectrecovery.Query)
	if r.Method != http.MethodPost || r.URL.Path != "/" || len(q) != 1 || len(q[objectrecovery.Query]) != 1 ||
		(operation != objectrecovery.Settle && operation != objectrecovery.ProveMultipartInitiation && operation != objectrecovery.CancelMultipartInitiation &&
			operation != objectrecovery.ProveMultipartPart && operation != objectrecovery.CancelMultipartPart) ||
		r.Header.Get("Content-Type") != "application/json" || payload == "UNSIGNED-PAYLOAD" ||
		r.Header.Get("Range") != "" || r.Header.Get("If-Match") != "" || r.Header.Get("If-None-Match") != "" ||
		r.Header.Get("If-Modified-Since") != "" || r.Header.Get("If-Unmodified-Since") != "" ||
		r.Header.Values(objectstorage.OwnedNodeReceiptHeader) != nil ||
		r.Header.Values(objectstorage.OwnedNodeMultipartReceiptHeader) != nil ||
		r.Header.Values(objectstorage.OwnedNodeAdmissionHeader) != nil {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	if err := h.config.Store.CanMutate(); err != nil {
		h.failure(w, r, id, err)
		return
	}
	body, err := readVerifiedRequestBody(w, r, payload, api.ObjectNodeRecoveryRequestMaxBytes)
	if err != nil {
		h.failure(w, r, id, err)
		return
	}
	if operation == objectrecovery.Settle {
		var settlement objectrecovery.Settlement
		if !decodeRecoveryRequest(body, &settlement) {
			h.failure(w, r, id, objectnode.ErrInvalid)
			return
		}
		result, err := h.config.Store.AcknowledgeRecovery(settlement)
		if err != nil {
			h.failure(w, r, id, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
		return
	}
	var proof any
	var snapshot objectnode.ReplicaCommit
	switch operation {
	case objectrecovery.CancelMultipartPart:
		var request objectrecovery.MultipartPartCancellation
		if !decodeRecoveryRequest(body, &request) {
			h.failure(w, r, id, objectnode.ErrInvalid)
			return
		}
		proof, snapshot, err = h.config.Store.CancelMultipartPart(request)
	case objectrecovery.ProveMultipartPart:
		var request objectrecovery.MultipartPart
		if !decodeRecoveryRequest(body, &request) {
			h.failure(w, r, id, objectnode.ErrInvalid)
			return
		}
		proof, snapshot, err = h.config.Store.ProveMultipartPart(request)
	case objectrecovery.CancelMultipartInitiation:
		var request objectrecovery.MultipartInitiationCancellation
		if !decodeRecoveryRequest(body, &request) {
			h.failure(w, r, id, objectnode.ErrInvalid)
			return
		}
		proof, snapshot, err = h.config.Store.CancelMultipartInitiation(request)
	default:
		var request objectrecovery.MultipartInitiation
		if !decodeRecoveryRequest(body, &request) {
			h.failure(w, r, id, objectnode.ErrInvalid)
			return
		}
		proof, snapshot, err = h.config.Store.ProveMultipartInitiation(request)
	}
	if err != nil {
		h.failure(w, r, id, err)
		return
	}
	w.waitForReadSnapshot = func(ctx context.Context) error {
		return h.config.Store.WaitForReplicaCommit(ctx, snapshot)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(proof)
}

func decodeRecoveryRequest(body []byte, dst any) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(dst) != nil || decoder.Decode(new(any)) != io.EOF {
		return false
	}
	canonical, err := json.Marshal(dst)
	var compact bytes.Buffer
	return err == nil && json.Compact(&compact, body) == nil && bytes.Equal(compact.Bytes(), canonical)
}
