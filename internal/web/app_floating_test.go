package web

import (
	"net/http"
	"testing"
)

func TestAppFloatingDefault(t *testing.T) {
	e, _ := appEnv(t)
	st := appState(t, e)
	if st["floating"] != false || st["floatingSupported"] != false {
		t.Fatalf("%v", st)
	}
}

func TestAppFloatingUnsupported(t *testing.T) {
	e, _ := appEnv(t)
	if code, raw := e.do(t, "PUT", "/api/app/floating", map[string]bool{"on": true}); code != http.StatusConflict {
		t.Fatalf("%d %s", code, raw)
	}
	e.srv.SetFloating(FloatingButton{Supported: false, Apply: func(bool) { t.Fatal("applied while unsupported") }})
	if code, raw := e.do(t, "PUT", "/api/app/floating", map[string]bool{"on": true}); code != http.StatusConflict {
		t.Fatalf("%d %s", code, raw)
	}
}

func TestAppFloatingToggle(t *testing.T) {
	e, _ := appEnv(t)
	var applied []bool
	e.srv.SetFloating(FloatingButton{Supported: true, Apply: func(on bool) { applied = append(applied, on) }})
	if code, raw := e.do(t, "PUT", "/api/app/floating", map[string]bool{"on": true}); code != http.StatusOK {
		t.Fatalf("%d %s", code, raw)
	}
	if st := appState(t, e); st["floating"] != true || st["floatingSupported"] != true {
		t.Fatalf("%v", st)
	}
	if code, raw := e.do(t, "PUT", "/api/app/floating", map[string]bool{"on": false}); code != http.StatusOK {
		t.Fatalf("%d %s", code, raw)
	}
	if st := appState(t, e); st["floating"] != false {
		t.Fatalf("%v", st)
	}
	if len(applied) != 2 || applied[0] != true || applied[1] != false {
		t.Fatalf("applied %v", applied)
	}
}
