package postgres

import (
	"context"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/metadata"
	"github.com/veryshyjelly/bifrost/internal/providers"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"testing"
)

type absentDeviceContacts struct{}

func (absentDeviceContacts) GetContact(context.Context, types.JID) (types.ContactInfo, error) {
	return types.ContactInfo{}, nil
}
func TestNativeMissingContactReport(t *testing.T) {
	r := newRunFixture(t)
	const id = "12025550123@c.us"
	r.bindBot(t, "200", id, "Alice")
	directory := &native.Directory{Session: "fixture-session", Check: func() error { return nil }, Contacts: absentDeviceContacts{}}
	text, err := metadata.New(r.f.store, directory, r.clients, "fixture-session", -100)
	if err != nil {
		t.Fatal(err)
	}
	c, err := metadata.NewCoordinator(r.f.store, text, r.pictures, r.inspector, metadata.RunOptions{Session: "fixture-session", OwnerID: 123, Management: -100})
	if err != nil {
		t.Fatal(err)
	}
	r.handlers["sync-target"] = c.Target
	run := r.admit(t, "missing-contact", "contact", id)
	r.drain(t, 1)
	var outcome string
	var effects int
	if err := r.f.store.pool.QueryRow(t.Context(), `SELECT outcome,(SELECT count(*) FROM effects WHERE job_id=t.job_id) FROM metadata_run_targets t WHERE run_id=$1`, run).Scan(&outcome, &effects); err != nil || outcome != "warning" || effects != 0 {
		t.Fatal(outcome, effects, err)
	}
}

type unavailablePicture struct{}

func (unavailablePicture) PictureURL(context.Context, string, string) (*string, error) {
	return nil, &providers.Error{Service: "whatsmeow", Operation: "picture", Code: "PICTURE_READ_FAILED", Retry: true}
}
func TestNativePictureReadBudget(t *testing.T) {
	r := newRunFixture(t)
	const id = "12345000000001@lid"
	r.bindBot(t, "200", id, "Alice")
	pictures, err := metadata.NewPictures(r.f.store, unavailablePicture{}, r.pclients, r.download, "fixture-session", -100, metadata.MaxPictureBytes)
	if err != nil {
		t.Fatal(err)
	}
	c, err := metadata.NewCoordinator(r.f.store, r.service, pictures, r.inspector, metadata.RunOptions{Session: "fixture-session", OwnerID: 123, Management: -100})
	if err != nil {
		t.Fatal(err)
	}
	r.handlers["sync-target"] = c.Target
	run := r.admit(t, "picture-read-budget", "contact", id)
	var start int64
	if err := r.f.store.pool.QueryRow(t.Context(), "SELECT id FROM jobs WHERE dedup=$1", "sync-start:"+run).Scan(&start); err != nil {
		t.Fatal(err)
	}
	if got := r.f.run(t, start, "sync-start", c.Start); got.State != delivery.Done {
		t.Fatal(got)
	}
	if _, err := r.f.store.pool.Exec(t.Context(), "UPDATE jobs SET attempts=3 WHERE id IN (SELECT job_id FROM metadata_run_targets WHERE run_id=$1)", run); err != nil {
		t.Fatal(err)
	}
	r.drain(t, 1)
	var outcome string
	var complete bool
	if err := r.f.store.pool.QueryRow(t.Context(), `SELECT t.outcome,(p.payload->>'TextComplete')::boolean FROM metadata_run_targets t JOIN metadata_text_plans p USING(job_id) WHERE t.run_id=$1`, run).Scan(&outcome, &complete); err != nil || outcome != "warning" || !complete || len(r.uploads) != 0 {
		t.Fatal(outcome, complete, err)
	}
}
