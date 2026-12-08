package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func peticionJly(s *Server, metodo, destino, cuerpo string, conToken bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(metodo, destino, strings.NewReader(cuerpo))
	req.Host = "localhost:8000"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(ownRequestHeader, "1")
	if conToken {
		req.Header.Set("Authorization", "Bearer "+s.apiToken)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	return w
}

func servidorJly() *Server {
	s := nuevoServidorDePrueba()
	s.initJly()
	return s
}

// Mandar mensajes al bot en nombre del usuario exige el token, como el resto
// de la API: nada de /api/jly/ puede quedar en la superficie pública.
func TestJlyRoutesRequireToken(t *testing.T) {
	s := servidorJly()
	for _, path := range []string{"/api/jly/state", "/api/jly/refresh", "/api/jly/send", "/api/jly/op", "/api/jly/click", "/api/jly/download"} {
		if isPublicAPIPath(path) {
			t.Fatalf("%s must not be public", path)
		}
		metodo := http.MethodPost
		if strings.HasSuffix(path, "/state") {
			metodo = http.MethodGet
		}
		if w := peticionJly(s, metodo, path, `{}`, false); w.Code != http.StatusUnauthorized {
			t.Errorf("%s without token: %d", path, w.Code)
		}
	}
}

// Las operaciones inválidas se rechazan antes de tocar Telegram, con un
// mensaje legible.
func TestJlyOpValidation(t *testing.T) {
	s := servidorJly()
	casos := map[string]string{
		`{"op":"mkdir","name":"tgdown_test"}`:        "letras",
		`{"op":"rm","index":3,"to":1}`:               "rango",
		`{"op":"seven","index":0,"password":"1234"}`: "contraseña",
		`{"op":"format"}`:                            "desconocida",
	}
	for cuerpo, aguja := range casos {
		w := peticionJly(s, http.MethodPost, "/api/jly/op", cuerpo, true)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: code %d", cuerpo, w.Code)
			continue
		}
		var resp map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if !strings.Contains(strings.ToLower(resp["error"]), aguja) {
			t.Errorf("%s: error %q no contiene %q", cuerpo, resp["error"], aguja)
		}
	}
}

func TestJlySendRejectsEmptyAndWrongMethod(t *testing.T) {
	s := servidorJly()
	if w := peticionJly(s, http.MethodPost, "/api/jly/send", `{"text":"   "}`, true); w.Code != http.StatusBadRequest {
		t.Errorf("empty text: %d", w.Code)
	}
	if w := peticionJly(s, http.MethodGet, "/api/jly/send", ``, true); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET send: %d", w.Code)
	}
	if w := peticionJly(s, http.MethodPost, "/api/jly/click", `{"message_id":0}`, true); w.Code != http.StatusBadRequest {
		t.Errorf("click without data: %d", w.Code)
	}
}

// Sin cliente de Telegram conectado, el estado responde igualmente con el
// error para que el panel lo muestre, en vez de colgarse o fallar con 500.
func TestJlyStateWithoutClient(t *testing.T) {
	s := servidorJly()
	w := peticionJly(s, http.MethodGet, "/api/jly/state", ``, true)
	if w.Code != http.StatusOK {
		t.Fatalf("code %d: %s", w.Code, w.Body.String())
	}
	var st struct {
		Ready bool   `json:"ready"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &st)
	if st.Ready || st.Error == "" {
		t.Fatalf("%+v", st)
	}
}
