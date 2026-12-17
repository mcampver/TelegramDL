package updater

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeGitHub sirve /repos/x/y/releases/latest con una versión mucho más nueva
// que la actual y un ejecutable para este sistema.
func fakeGitHub(t *testing.T) {
	t.Helper()
	name := fmt.Sprintf("TelegramDL_%s_%s.zip", systemKeywords()[0], archKeywords()[0])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(releaseGitHub{
			TagName: "v99.0.0",
			Body:    "notas",
			Assets:  []assetGitHub{{Name: name, URL: "https://example.test/app", Size: 1000}},
		})
	}))
	t.Cleanup(srv.Close)
	old := githubAPI
	githubAPI = srv.URL
	t.Cleanup(func() { githubAPI = old })
}

func newTestUpdater(custom string) *AppUpdater {
	return &AppUpdater{currentVersion: "2.7.9", repoURL: "x/y", customBuild: custom, progress: Progress{Status: "idle"}}
}

// Una compilación oficial sí recibe el ejecutable nuevo.
func TestCheckForUpdateOfficialBuildOffersUpdate(t *testing.T) {
	fakeGitHub(t)
	rel, asset, err := newTestUpdater("").CheckForUpdate()
	if err != nil || rel == nil || asset == nil {
		t.Fatalf("expected update, got rel=%v asset=%v err=%v", rel, asset, err)
	}
}

// Una compilación propia (con JLY) no debe ofrecerse a sustituirse por la
// oficial: eso fue lo que borró la integración con el bot el 2026-12-17. Sigue
// devolviendo la release para que el panel muestre las notas.
func TestCheckForUpdateCustomBuildNeverOffersInstall(t *testing.T) {
	fakeGitHub(t)
	rel, asset, err := newTestUpdater("jly").CheckForUpdate()
	if err != nil {
		t.Fatal(err)
	}
	if asset != nil {
		t.Fatalf("custom build was offered asset %q", asset.Name)
	}
	if rel == nil || rel.TagName != "v99.0.0" {
		t.Fatalf("release info should still be returned, got %+v", rel)
	}
}

// Aunque alguien llegue a InstallUpdate con una release válida, una
// compilación propia se niega a reemplazarse.
func TestInstallUpdateRefusedOnCustomBuild(t *testing.T) {
	rel := &ReleaseInfo{TagName: "v99.0.0", asset: ReleaseAsset{DownloadURL: "https://example.test/app"}}
	if err := newTestUpdater("jly").InstallUpdate(rel); err == nil {
		t.Fatal("InstallUpdate should refuse on a custom build")
	}
}
