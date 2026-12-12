package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	org   = "01a26841-149b-71e0-b213-320ddc7250aa"
	agent = "01a26841-14d7-7d71-a492-0f167a9ae637"
)

func open(t *testing.T) (*Workspace, string) {
	t.Helper()
	root := t.TempDir()
	s := NewStore(root)
	tick := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { tick = tick.Add(time.Second); return tick }
	w, err := s.Open(org, agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w, filepath.Join(root, org, agent)
}

func TestCleanAcceptsWorkspaceForms(t *testing.T) {
	for in, want := range map[string]string{
		"":                   ".",
		".":                  ".",
		"/workspace":         ".",
		"/workspace/a/b.txt": "a/b.txt",
		"/a/./b.txt":         "a/b.txt",
		"./notas.md":         "notas.md",
		"a\\b.txt":           "a/b.txt",
		// path.Clean resolve ".." contra a raiz: nunca sai do workspace.
		"/workspace/../../etc": "etc",
	} {
		got, err := Clean(in)
		if err != nil || got != want {
			t.Fatalf("Clean(%q) = %q, %v; quer %q", in, got, err, want)
		}
	}
	if _, err := Clean("a\x00b"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("byte nulo aceito: %v", err)
	}
}

func TestOpenRejectsNonUUID(t *testing.T) {
	s := NewStore(t.TempDir())
	for _, ids := range [][2]string{{"..", agent}, {org, "../x"}, {org, "abc"}} {
		if _, err := s.Open(ids[0], ids[1]); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("Open(%q,%q) aceito: %v", ids[0], ids[1], err)
		}
	}
}

func TestWriteReadEditDeleteWithHistoryAndTrash(t *testing.T) {
	w, dir := open(t)
	existed, err := w.Write("docs/notas.md", []byte("linha 1\n"), WriteOptions{KeepHistory: true})
	if err != nil || existed {
		t.Fatalf("Write novo: existed=%v err=%v", existed, err)
	}
	existed, err = w.Write("/workspace/docs/notas.md", []byte("linha 1\nlinha 2\n"), WriteOptions{KeepHistory: true})
	if err != nil || !existed {
		t.Fatalf("Write sobre existente: existed=%v err=%v", existed, err)
	}
	if err := w.Edit("docs/notas.md", "linha 2", "linha dois"); err != nil {
		t.Fatal(err)
	}
	text, truncated, err := w.ReadText("docs/notas.md", 0)
	if err != nil || truncated || text != "linha 1\nlinha dois\n" {
		t.Fatalf("ReadText = %q, %v, %v", text, truncated, err)
	}
	hist, _, err := w.List(".nexora/history/docs", "", false, true)
	if err != nil || len(hist) != 2 {
		t.Fatalf("histórico = %v, %v; quer 2 versões", hist, err)
	}
	dest, err := w.Delete("docs/notas.md", false)
	if err != nil || !strings.HasPrefix(dest, ".nexora/trash/") {
		t.Fatalf("Delete = %q, %v", dest, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "docs", "notas.md")); !os.IsNotExist(err) {
		t.Fatal("arquivo continua no lugar após Delete")
	}
	if _, err := os.Stat(filepath.Join(dir, dest)); err != nil {
		t.Fatalf("arquivo não foi para a lixeira: %v", err)
	}
}

func TestEditNeedsExactlyOneMatch(t *testing.T) {
	w, _ := open(t)
	if _, err := w.Write("a.txt", []byte("x x"), WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := w.Edit("a.txt", "y", "z"); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("sem ocorrência: %v", err)
	}
	if err := w.Edit("a.txt", "x", "z"); !errors.Is(err, ErrManyMatches) {
		t.Fatalf("duas ocorrências: %v", err)
	}
}

func TestInternalFolderIsProtected(t *testing.T) {
	w, _ := open(t)
	if _, err := w.Write(".nexora/history/x", []byte("forjado"), WriteOptions{}); !errors.Is(err, ErrInternal) {
		t.Fatalf("escrita na pasta interna aceita: %v", err)
	}
	if _, err := w.Write("a.txt", []byte("a"), WriteOptions{KeepHistory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write("a.txt", []byte("b"), WriteOptions{KeepHistory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Delete(".nexora", true); !errors.Is(err, ErrInternal) {
		t.Fatalf("apagar a pasta interna inteira aceito: %v", err)
	}
	if _, err := w.Delete(".nexora/history", false); !errors.Is(err, ErrInternal) {
		t.Fatalf("agente apagou o histórico: %v", err)
	}
	entries, _, err := w.List(".", "", true, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if isInternal(e.Path) {
			t.Fatalf("pasta interna listada sem pedir: %v", e)
		}
	}
}

func TestSymlinkOutsideIsRefused(t *testing.T) {
	w, dir := open(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "segredo.txt")
	if err := os.WriteFile(secret, []byte("não pode vazar"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Um comando no sandbox pode criar um symlink apontando para fora.
	if err := os.Symlink(secret, filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "fora")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.Read("link.txt", 0); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("leitura por symlink para fora: %v", err)
	}
	if _, err := w.Write("fora/novo.txt", []byte("x"), WriteOptions{}); err == nil {
		t.Fatal("escrita por symlink de pasta para fora aceita")
	}
	if _, err := os.Stat(filepath.Join(outside, "novo.txt")); !os.IsNotExist(err) {
		t.Fatal("arquivo criado fora do workspace")
	}
	if err := w.Edit("link.txt", "pode", "deve"); err == nil {
		t.Fatal("edição por symlink para fora aceita")
	}
	data, _ := os.ReadFile(secret)
	if string(data) != "não pode vazar" {
		t.Fatal("arquivo de fora foi alterado")
	}
}

func TestListGlobRecursiveAndLimits(t *testing.T) {
	w, _ := open(t)
	for _, p := range []string{"a.md", "b.txt", "sub/c.md", "sub/deep/d.md"} {
		if _, err := w.Write(p, []byte(p), WriteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	top, _, err := w.List(".", "", false, false)
	if err != nil || len(top) != 3 {
		t.Fatalf("lista da raiz = %v, %v; quer a.md, b.txt, sub", top, err)
	}
	md, _, err := w.List("", "*.md", true, false)
	if err != nil || len(md) != 3 {
		t.Fatalf("glob *.md recursivo = %v, %v", md, err)
	}
	if _, _, err := w.List("a.md", "", false, false); !errors.Is(err, ErrNotDir) {
		t.Fatalf("listar arquivo: %v", err)
	}
	if _, _, err := w.List("nao-existe", "", false, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("listar pasta inexistente: %v", err)
	}
	if _, _, err := w.List(".", "[", false, false); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("glob inválido: %v", err)
	}
}

func TestReadLimitsAndBinary(t *testing.T) {
	w, _ := open(t)
	if _, err := w.Write("grande.txt", []byte(strings.Repeat("a", 100)), WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	data, truncated, err := w.Read("grande.txt", 10)
	if err != nil || !truncated || len(data) != 10 {
		t.Fatalf("Read com limite = %d bytes, truncated=%v, %v", len(data), truncated, err)
	}
	if _, err := w.Write("bin", []byte{0, 1, 2}, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.ReadText("bin", 0); !errors.Is(err, ErrBinary) {
		t.Fatalf("binário lido como texto: %v", err)
	}
	if _, err := w.Write("x", make([]byte, MaxFileBytes+1), WriteOptions{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("arquivo acima do limite: %v", err)
	}
}
