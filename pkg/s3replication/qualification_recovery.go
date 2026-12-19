package s3replication

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"maps"

	"github.com/onebox-faas/faas/pkg/api"
)

var errQualificationInterruption = errors.New("qualification stopped at a durable checkpoint")

type qualificationMultipartCheckpoint struct {
	Repository
	upload string
	parts  map[int32]VerifiedPart
}

func (s *qualificationMultipartCheckpoint) SaveMultipartProgress(ctx context.Context, work Work) error {
	if err := s.Repository.SaveMultipartProgress(ctx, work); err != nil {
		return err
	}
	if len(work.Multipart.Parts) > 0 {
		s.upload, s.parts = work.UploadID, maps.Clone(work.Multipart.Parts)
		return errQualificationInterruption
	}
	return nil
}

type qualificationMultipartResume struct {
	Placement
	checkpoint *qualificationMultipartCheckpoint
	partsSent  int
	cancel     context.CancelFunc
	violation  error
}

func (p *qualificationMultipartResume) SendPart(ctx context.Context, work Work, part int32, data io.Reader, size int64, checksum string) (VerifiedPart, error) {
	if _, saved := p.checkpoint.parts[part]; saved || work.UploadID != p.checkpoint.upload {
		return VerifiedPart{}, p.reject("replacement worker tried to upload a confirmed part or changed sessions")
	}
	p.partsSent++
	return p.Placement.SendPart(ctx, work, part, data, size, checksum)
}

func (p *qualificationMultipartResume) BeginMultipart(context.Context, Work, Proof) (api.ObjectMultipartUpload, error) {
	return api.ObjectMultipartUpload{}, p.reject("replacement worker tried to create a second multipart session")
}

func (p *qualificationMultipartResume) reject(message string) error {
	p.violation = errors.New(message)
	p.cancel()
	return p.violation
}

type qualificationMarkerAck struct {
	Placement
	receipt api.ObjectDeletion
}

func (p *qualificationMarkerAck) DeleteMarker(ctx context.Context, w Work) (api.ObjectDeletion, error) {
	receipt, err := p.Placement.DeleteMarker(ctx, w)
	if err == nil && receipt.State == "completed" {
		p.receipt = receipt
		return api.ObjectDeletion{}, errQualificationInterruption
	}
	return receipt, err
}

func (r qualificationRun) multipart(ctx context.Context, e *QualificationEvidence) (qualificationObject, error) {
	large, err := r.put(ctx, r.policy.Prefix+"multipart", "", io.LimitReader(rand.Reader, qualificationMultipartSize))
	if err != nil {
		return large, err
	}
	checkpoint := &qualificationMultipartCheckpoint{Repository: r.Store}
	first := Worker{Store: checkpoint, Placement: r.Placement}
	if err := r.interrupt(ctx, first, large.Key, large.ID, func() bool { return checkpoint.upload != "" }); err != nil {
		return large, err
	}
	row, err := r.readWork(ctx, large.Key, large.ID)
	if err != nil || !immutableID(checkpoint.upload) || row.State != "pending" || row.Upload != checkpoint.upload {
		return large, errors.Join(errors.New("part upload did not leave a durable session checkpoint"), err)
	}

	resumeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	resume := &qualificationMultipartResume{Placement: r.Placement, checkpoint: checkpoint, cancel: cancel}
	replacement := Worker{Store: r.Store, Placement: resume}
	sample, err := r.verifyCopy(resumeCtx, replacement, &large, "multipart_resume")
	if err != nil || resume.violation != nil {
		return large, errors.Join(resume.violation, err)
	}
	if resume.partsSent == 0 {
		return large, errors.New("qualification did not resume any remaining multipart work")
	}
	e.MultipartPartsReused = len(checkpoint.parts)
	e.Samples = append(e.Samples, sample)
	return large, nil
}

func (r qualificationRun) interrupt(ctx context.Context, worker Worker, key, version string, interrupted func() bool) error {
	return waitQualification(ctx, func() (bool, error) {
		row, err := r.readWork(ctx, key, version)
		if err != nil {
			return false, err
		}
		if row.State != "pending" {
			return false, errors.New("qualification work finished before reaching its interruption checkpoint")
		}
		_, err = worker.RunOnce(ctx, r.policy.ID)
		return interrupted(), err
	})
}
