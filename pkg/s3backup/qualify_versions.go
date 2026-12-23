package s3backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// QualifyVersionedCleanup checks conditional writes and exact-version
// deletion on one newly created probe key beneath the supplied prefix.
func (t *Target) QualifyVersionedCleanup(ctx context.Context, prefix string) (err error) {
	probe := makeBackupVersionProbe(t, prefix)
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if cleanupErr := probe.cleanup(cleanupCtx); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("clean up qualification key %q: %w", probe.key, cleanupErr))
		}
	}()
	if err := probe.seed(ctx); err != nil {
		return fmt.Errorf("seed cleanup probe %q: %w", probe.key, err)
	}
	if err := probe.deleteVersion(ctx, probe.older); err != nil {
		return fmt.Errorf("delete exact cleanup probe version of %q: %w", probe.key, err)
	}
	if err := probe.verifyDeletion(ctx); err != nil {
		return fmt.Errorf("verify exact deletion of qualification key %q: %w", probe.key, err)
	}
	return nil
}

type backupVersionProbe struct {
	target          *Target
	key             string
	body            []byte
	older           string
	newer           string
	marker          string
	writeStarted    bool
	markerRequested bool
}

func makeBackupVersionProbe(target *Target, prefix string) *backupVersionProbe {
	key := prefix + rand.Text() + "/probe"
	return &backupVersionProbe{target: target, key: key, body: []byte("Gregale backup version probe " + rand.Text())}
}

func (p *backupVersionProbe) seed(ctx context.Context) error {
	if err := p.target.RequireVersioned(ctx); err != nil {
		return err
	}
	if err := p.checkInventory(ctx); err != nil {
		return fmt.Errorf("check unused probe key: %w", err)
	}
	p.writeStarted = true
	size := int64(len(p.body))
	older, err := p.target.PutVersion(ctx, p.key, bytes.NewReader(p.body), size)
	if err != nil {
		return fmt.Errorf("write first probe version: %w", err)
	}
	if !ValidVersionID(older) {
		return errors.New("first probe write supplied no immutable version ID")
	}
	p.older = older

	// The policy guard and journal rely on create-only and conditional writes.
	_, createErr := p.target.PutVersion(ctx, p.key, bytes.NewReader(p.body), size)
	replaceErr := p.target.Replace(ctx, p.key, `"wrong-probe-`+rand.Text()+`"`, bytes.NewReader(p.body), size)
	if !errors.Is(createErr, ErrPrecondition) || !errors.Is(replaceErr, ErrPrecondition) {
		return errors.Join(errors.New("destination did not reject both stale cleanup probe writes"), createErr, replaceErr)
	}
	newer, err := p.target.put(ctx, p.key, bytes.NewReader(p.body), size, nil, nil)
	if err != nil {
		return fmt.Errorf("write identical second probe version: %w", err)
	}
	if !ValidVersionID(newer) || newer == p.older {
		return errors.New("second probe write supplied no distinct immutable version ID")
	}
	p.newer = newer

	// An unqualified delete here deliberately creates the marker. Only the
	// probe setup uses this form, for the newly seeded fixture key.
	p.markerRequested = true
	out, err := p.target.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &p.target.bucket, Key: &p.key})
	if err != nil {
		return fmt.Errorf("create probe delete marker: %w", err)
	}
	marker := aws.ToString(out.VersionId)
	if !ValidVersionID(marker) || marker == p.older || marker == p.newer {
		return errors.New("probe delete marker supplied no distinct immutable version ID")
	}
	p.marker = marker
	if !aws.ToBool(out.DeleteMarker) {
		return errors.New("probe delete response did not confirm marker creation")
	}
	if err := p.checkInventory(ctx, p.dataVersion(p.older), p.dataVersion(p.newer), p.deleteMarker()); err != nil {
		return err
	}
	if err := p.checkPayload(ctx, p.older); err != nil {
		return err
	}
	return p.checkPayload(ctx, p.newer)
}

func (p *backupVersionProbe) deleteVersion(ctx context.Context, version string) error {
	if !ValidVersionID(version) || version != p.older && version != p.newer && version != p.marker {
		return errors.New("probe deletion requires an exact version created by the probe")
	}
	if version != p.marker {
		return p.target.DeleteVersion(ctx, p.key, version)
	}
	_, err := p.target.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: &p.target.bucket, Key: &p.key, VersionId: &version,
	})
	return err
}

func (p *backupVersionProbe) verifyDeletion(ctx context.Context) error {
	if err := p.checkInventory(ctx, p.dataVersion(p.newer), p.deleteMarker()); err != nil {
		return err
	}
	body, err := p.target.OpenVersion(ctx, p.key, p.older)
	if body != nil {
		_ = body.Close()
	}
	if err == nil {
		return fmt.Errorf("deleted version %q is still readable", p.older)
	}
	if !errors.Is(err, ErrMissing) {
		return fmt.Errorf("could not establish absence of deleted version %q: %w", p.older, err)
	}
	if err := p.checkPayload(ctx, p.newer); err != nil {
		return err
	}
	body, err = p.target.Open(ctx, p.key)
	if body != nil {
		_ = body.Close()
	}
	if err == nil {
		return errors.New("probe key is no longer hidden by its delete marker")
	}
	if !errors.Is(err, ErrMissing) {
		return fmt.Errorf("could not establish probe key visibility: %w", err)
	}
	return nil
}

func (p *backupVersionProbe) checkPayload(ctx context.Context, version string) error {
	body, err := p.target.OpenVersion(ctx, p.key, version)
	if err != nil {
		return fmt.Errorf("read probe version %q: %w", version, err)
	}
	defer func() { _ = body.Close() }()
	data, err := io.ReadAll(io.LimitReader(body, int64(len(p.body))+1))
	if err != nil {
		return fmt.Errorf("read probe version %q body: %w", version, err)
	}
	if !bytes.Equal(data, p.body) {
		return fmt.Errorf("probe version %q returned unexpected bytes", version)
	}
	return nil
}

func (p *backupVersionProbe) dataVersion(id string) ListedObjectVersion {
	return ListedObjectVersion{Key: p.key, VersionID: id, SizeBytes: int64(len(p.body))}
}

func (p *backupVersionProbe) deleteMarker() ListedObjectVersion {
	return ListedObjectVersion{Key: p.key, VersionID: p.marker, Latest: true, DeleteMarker: true}
}

func (p *backupVersionProbe) checkInventory(ctx context.Context, expected ...ListedObjectVersion) error {
	got, err := p.inventory(ctx)
	if err != nil {
		return err
	}
	want := make(map[string]ListedObjectVersion, len(expected))
	for _, version := range expected {
		want[version.VersionID] = version
	}
	if !maps.Equal(got, want) {
		return fmt.Errorf("probe version inventory = %v, want %v", got, want)
	}
	return nil
}

func (p *backupVersionProbe) inventory(ctx context.Context) (map[string]ListedObjectVersion, error) {
	versions := make(map[string]ListedObjectVersion)
	var cursor VersionCursor
	// The probe creates at most three entries. Accept pagination, but a
	// large or inconsistent listing cannot prove the probe's identity.
	for range 4 {
		page, err := p.target.ListVersions(ctx, p.key, "", cursor)
		if err != nil {
			return nil, fmt.Errorf("list probe versions: %w", err)
		}
		if len(page.Prefixes) != 0 {
			return nil, errors.New("probe version inventory contains an unexpected group")
		}
		for _, version := range page.Objects {
			_, seen := versions[version.VersionID]
			if version.Key != p.key || !ValidVersionID(version.VersionID) || seen || len(versions) == 3 {
				return nil, errors.New("probe version inventory contains an unexpected or repeated version")
			}
			versions[version.VersionID] = version
		}
		if page.Next == (VersionCursor{}) {
			return versions, nil
		}
		if page.Next.Key != p.key || page.Next == cursor {
			return nil, errors.New("probe version inventory returned an invalid continuation")
		}
		cursor = page.Next
	}
	return nil, errors.New("probe version inventory exceeded its page limit")
}

func (p *backupVersionProbe) cleanup(ctx context.Context) error {
	if !p.writeStarted {
		return nil
	}
	listed, err := p.inventory(ctx)
	if err != nil {
		return err
	}
	var dataVersions []string
	marker := p.marker
	for id, version := range listed {
		if version.DeleteMarker {
			if !p.markerRequested || id == p.older || id == p.newer || marker != "" && marker != id {
				return fmt.Errorf("probe key contains an unexpected delete marker %q", id)
			}
			marker = id
			continue
		}
		if id == p.marker {
			return fmt.Errorf("probe marker %q was listed as a data version", id)
		}
		if id != p.older && id != p.newer {
			// A committed write may have lost its response. Verify the
			// exact version's probe token before including it in cleanup.
			if err := p.checkPayload(ctx, id); err != nil {
				return err
			}
		}
		dataVersions = append(dataVersions, id)
	}
	p.marker = marker
	// Keep the marker in place until the data versions have been removed.
	var deleteErrors []error
	for _, id := range dataVersions {
		if err := p.target.DeleteVersion(ctx, p.key, id); err != nil {
			deleteErr := fmt.Errorf("delete probe version %q: %w", id, err)
			if errors.Is(err, ErrVersionDeleteRejected) {
				return errors.Join(append(deleteErrors, deleteErr)...)
			}
			deleteErrors = append(deleteErrors, deleteErr)
		}
	}
	// A delete with a lost response may already be visible in the inventory.
	remaining, err := p.inventory(ctx)
	if err != nil {
		return errors.Join(append(deleteErrors, err)...)
	}
	if len(remaining) == 0 {
		return nil
	}
	if len(remaining) != 1 || remaining[p.marker] != p.deleteMarker() {
		return errors.Join(append(deleteErrors, fmt.Errorf("unexpected remaining probe versions: %v", remaining))...)
	}
	deleteErr := p.deleteVersion(ctx, p.marker)
	if err := p.checkInventory(ctx); err != nil {
		return errors.Join(deleteErr, err)
	}
	return nil
}
