package main

// Защита локального API: DNS-rebinding (Host) и CSRF (Sec-Fetch-Site /
// Origin) — чужая вкладка браузера не может дёрнуть изменяющий эндпоинт.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalGuard(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := localGuard(8787, ok)
	cases := []struct {
		name, method, host string
		hdr                map[string]string
		want               int
	}{
		{"GET своего дашборда", "GET", "127.0.0.1:8787", nil, 200},
		{"GET через localhost:порт", "GET", "localhost:8787", nil, 200},
		{"Host без порта", "GET", "localhost", nil, 403},
		{"чужой домен (rebinding)", "GET", "evil.example:8787", nil, 403},
		{"другой порт", "GET", "127.0.0.1:9999", nil, 403},
		{"POST со своей страницы", "POST", "127.0.0.1:8787",
			map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://127.0.0.1:8787"}, 200},
		{"POST с чужого сайта", "POST", "127.0.0.1:8787",
			map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}, 403},
		{"POST с соседнего порта localhost", "POST", "127.0.0.1:8787",
			map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "http://127.0.0.1:3000"}, 403},
		{"POST старым браузером с чужим Origin", "POST", "127.0.0.1:8787",
			map[string]string{"Origin": "https://evil.example"}, 403},
		{"POST старым браузером со своим Origin", "POST", "127.0.0.1:8787",
			map[string]string{"Origin": "http://127.0.0.1:8787"}, 200},
		{"POST без браузерных заголовков (curl)", "POST", "127.0.0.1:8787", nil, 200},
		{"GET с чужого сайта (ответ не читается — не CSRF)", "GET", "127.0.0.1:8787",
			map[string]string{"Sec-Fetch-Site": "cross-site"}, 200},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "/api/run", nil)
		r.Host = c.host
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: %d, хочу %d", c.name, w.Code, c.want)
		}
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := writeFileAtomic(p, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(p, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil || string(b) != "two" {
		t.Fatalf("содержимое %q, %v", b, err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		names := []string{}
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Errorf("остались временные файлы: %v", names)
	}
	// каталога нет — ошибка, а не паника и не мусор
	if err := writeFileAtomic(filepath.Join(dir, "nope", "x.json"), []byte("x"), 0o644); err == nil {
		t.Error("запись в несуществующий каталог прошла без ошибки")
	}
}
