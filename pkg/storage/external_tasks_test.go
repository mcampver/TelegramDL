package storage

import (
	"errors"
	"testing"
	"time"
)

func TestExternalTaskRoundTripAndDelete(t *testing.T) {
	st := newTestStorage(t)

	if _, err := st.LoadExternalTask("x"); !errors.Is(err, ErrExternalTaskNotFound) {
		t.Fatalf("missing task: want ErrExternalTaskNotFound, got %v", err)
	}
	if err := st.SaveExternalTask("x", "youtube", `{"a":1}`); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveExternalTask("x", "youtube", `{"a":2}`); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := st.LoadExternalTask("x")
	if err != nil || got != `{"a":2}` {
		t.Fatalf("got %q, %v", got, err)
	}

	// Borrar la descarga arrastra su tarea externa.
	if err := st.SaveDownload(DownloadItem{ID: "x", Status: "queued", Source: "youtube"}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteDownload("x"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadExternalTask("x"); !errors.Is(err, ErrExternalTaskNotFound) {
		t.Fatalf("task should be gone with its download, got %v", err)
	}
}

func TestClearFinishedKeepsFreshOrphanTasks(t *testing.T) {
	st := newTestStorage(t)

	// Recién creada y sin descarga todavía: es la ventana entre guardar la
	// tarea y encolar. No se debe borrar.
	if err := st.SaveExternalTask("fresh", "youtube", "{}"); err != nil {
		t.Fatal(err)
	}
	// Huérfana vieja: sí se borra.
	if err := st.SaveExternalTask("old", "youtube", "{}"); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * orphanExternalTaskAge).Unix()
	if _, err := st.db.Exec("UPDATE external_tasks SET created_at=? WHERE download_id='old'", old); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClearFinishedDownloads(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadExternalTask("fresh"); err != nil {
		t.Fatalf("fresh task removed: %v", err)
	}
	if _, err := st.LoadExternalTask("old"); !errors.Is(err, ErrExternalTaskNotFound) {
		t.Fatalf("old orphan should be removed, got %v", err)
	}
}
