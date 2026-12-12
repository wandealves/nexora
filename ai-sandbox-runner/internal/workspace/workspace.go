// Package workspace guarda os arquivos de cada agente em
// ROOT/{organização}/{agente} e faz as operações de arquivo pedidas pelo
// engine (ferramentas fs_*) e pela API (tela Arquivos).
//
// Todo acesso passa por os.Root: caminhos com "..", absolutos ou symlinks
// que apontem para fora da pasta do agente são recusados pelo próprio Go,
// inclusive se o symlink for criado por um comando do agente no sandbox.
package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Pasta interna: histórico de versões e lixeira. As ferramentas do agente
// não podem escrever nela, para ele não apagar o próprio histórico.
const Internal = ".nexora"

const (
	MaxListEntries = 1000
	MaxFileBytes   = 10 << 20 // 10 MB por arquivo
	dirPerm        = 0o750
	filePerm       = 0o640
)

var (
	ErrNotFound    = errors.New("arquivo ou pasta não encontrado")
	ErrInvalidPath = errors.New("caminho inválido ou fora do workspace")
	ErrIsDir       = errors.New("o caminho é uma pasta")
	ErrNotDir      = errors.New("o caminho não é uma pasta")
	ErrTooLarge    = errors.New("arquivo maior que o limite")
	ErrInternal    = errors.New("a pasta .nexora é reservada")
	ErrNoMatch     = errors.New("o trecho a substituir não foi encontrado")
	ErrManyMatches = errors.New("o trecho a substituir aparece mais de uma vez")
	ErrBinary      = errors.New("o arquivo não é texto")
)

var idPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidID diz se o identificador tem formato de UUID (organização, agente).
func ValidID(id string) bool { return idPattern.MatchString(id) }

// Store abre os workspaces sob uma raiz.
type Store struct {
	root string
	now  func() time.Time
}

func NewStore(root string) *Store { return &Store{root: root, now: time.Now} }

// SubPath é o caminho do workspace relativo à raiz (usado no mount do sandbox).
func SubPath(org, agent string) string { return org + "/" + agent }

// Open abre (criando, se preciso) o workspace do agente.
func (s *Store) Open(org, agent string) (*Workspace, error) {
	if !ValidID(org) || !ValidID(agent) {
		return nil, ErrInvalidPath
	}
	base, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, fmt.Errorf("abrir raiz dos workspaces: %w", err)
	}
	defer base.Close()
	if err := base.MkdirAll(SubPath(org, agent), dirPerm); err != nil {
		return nil, fmt.Errorf("criar workspace: %w", err)
	}
	r, err := base.OpenRoot(SubPath(org, agent))
	if err != nil {
		return nil, fmt.Errorf("abrir workspace: %w", err)
	}
	return &Workspace{r: r, now: s.now}, nil
}

// Workspace é a pasta de um agente. Feche com Close.
type Workspace struct {
	r   *os.Root
	now func() time.Time
}

func (w *Workspace) Close() error { return w.r.Close() }

// Entry é um item de uma listagem.
type Entry struct {
	Path     string    `json:"path"`
	Type     string    `json:"type"` // file | dir | symlink
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// Clean normaliza um caminho vindo do modelo ou do usuário. Aceita
// "/workspace/x", "/x", "./x" e "x"; "" e "." são a raiz. Recusa "..".
func Clean(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if strings.ContainsRune(p, 0) {
		return "", ErrInvalidPath
	}
	p = strings.TrimPrefix(p, "/workspace")
	p = path.Clean("/" + p)
	if p == "/" {
		return ".", nil
	}
	p = strings.TrimPrefix(p, "/")
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", ErrInvalidPath
		}
	}
	return p, nil
}

func isInternal(p string) bool { return p == Internal || strings.HasPrefix(p, Internal+"/") }

// List lista uma pasta. Com recursive, desce nas subpastas (até
// MaxListEntries itens). glob filtra pelo nome (padrão de path.Match).
// A pasta interna só aparece se includeInternal.
func (w *Workspace) List(dir, glob string, recursive, includeInternal bool) ([]Entry, bool, error) {
	dir, err := Clean(dir)
	if err != nil {
		return nil, false, err
	}
	if glob != "" {
		if _, err := path.Match(glob, "x"); err != nil {
			return nil, false, ErrInvalidPath
		}
	}
	info, err := w.r.Stat(dir)
	if err != nil {
		return nil, false, mapErr(err)
	}
	if !info.IsDir() {
		return nil, false, ErrNotDir
	}
	var out []Entry
	truncated := false
	walk := func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // item sumiu ou sem permissão: segue
		}
		if p == dir {
			return nil
		}
		if !includeInternal && isInternal(p) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if glob == "" || matches(glob, p) {
			if len(out) >= MaxListEntries {
				truncated = true
				return fs.SkipAll
			}
			out = append(out, entry(p, d))
		}
		if d.IsDir() && !recursive {
			return fs.SkipDir
		}
		return nil
	}
	if err := fs.WalkDir(w.r.FS(), dir, walk); err != nil {
		return nil, false, mapErr(err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, truncated, nil
}

func matches(glob, p string) bool {
	if ok, _ := path.Match(glob, path.Base(p)); ok {
		return true
	}
	ok, _ := path.Match(glob, p)
	return ok
}

func entry(p string, d fs.DirEntry) Entry {
	e := Entry{Path: p, Type: "file"}
	switch {
	case d.Type()&fs.ModeSymlink != 0:
		e.Type = "symlink"
	case d.IsDir():
		e.Type = "dir"
	}
	if info, err := d.Info(); err == nil {
		e.Modified = info.ModTime().UTC()
		if e.Type == "file" {
			e.Size = info.Size()
		}
	}
	return e
}

// Read lê até max bytes de um arquivo; truncated diz se havia mais.
func (w *Workspace) Read(p string, max int64) ([]byte, bool, error) {
	p, err := Clean(p)
	if err != nil {
		return nil, false, err
	}
	f, err := w.r.Open(p)
	if err != nil {
		return nil, false, mapErr(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, mapErr(err)
	}
	if info.IsDir() {
		return nil, false, ErrIsDir
	}
	if max <= 0 || max > MaxFileBytes {
		max = MaxFileBytes
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, false, mapErr(err)
	}
	if int64(len(data)) > max {
		return data[:max], true, nil
	}
	return data, false, nil
}

// ReadText lê um arquivo de texto (recusa binários).
func (w *Workspace) ReadText(p string, max int64) (string, bool, error) {
	data, truncated, err := w.Read(p, max)
	if err != nil {
		return "", false, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", false, ErrBinary
	}
	return string(data), truncated, nil
}

// WriteOptions controla uma gravação.
type WriteOptions struct {
	// KeepHistory guarda a versão anterior em .nexora/history.
	KeepHistory bool
	// AllowInternal permite gravar na pasta interna (nunca para o agente).
	AllowInternal bool
}

// Write cria ou substitui um arquivo, criando as pastas que faltarem.
// Devolve true se o arquivo já existia.
func (w *Workspace) Write(p string, data []byte, opt WriteOptions) (bool, error) {
	p, err := Clean(p)
	if err != nil {
		return false, err
	}
	if p == "." {
		return false, ErrIsDir
	}
	if isInternal(p) && !opt.AllowInternal {
		return false, ErrInternal
	}
	if len(data) > MaxFileBytes {
		return false, ErrTooLarge
	}
	existed := false
	if info, err := w.r.Lstat(p); err == nil {
		if info.IsDir() {
			return false, ErrIsDir
		}
		existed = true
		if opt.KeepHistory && info.Mode().IsRegular() {
			if err := w.snapshot(p); err != nil {
				return false, err
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, mapErr(err)
	}
	if dir := path.Dir(p); dir != "." {
		if err := w.r.MkdirAll(dir, dirPerm); err != nil {
			return false, mapErr(err)
		}
	}
	// Grava num temporário e renomeia: quem lê nunca vê o arquivo pela metade.
	tmp := path.Join(path.Dir(p), fmt.Sprintf(".%s.%d.tmp", path.Base(p), w.now().UnixNano()))
	if err := w.r.WriteFile(tmp, data, filePerm); err != nil {
		return false, mapErr(err)
	}
	if err := w.r.Rename(tmp, p); err != nil {
		_ = w.r.Remove(tmp)
		return false, mapErr(err)
	}
	return existed, nil
}

// Edit substitui um trecho que aparece exatamente uma vez.
func (w *Workspace) Edit(p, old, replacement string) error {
	if old == "" {
		return ErrNoMatch
	}
	clean, err := Clean(p)
	if err != nil {
		return err
	}
	if isInternal(clean) {
		return ErrInternal
	}
	text, truncated, err := w.ReadText(clean, MaxFileBytes)
	if err != nil {
		return err
	}
	if truncated {
		return ErrTooLarge
	}
	switch strings.Count(text, old) {
	case 0:
		return ErrNoMatch
	case 1:
	default:
		return ErrManyMatches
	}
	_, err = w.Write(clean, []byte(strings.Replace(text, old, replacement, 1)), WriteOptions{KeepHistory: true})
	return err
}

// Delete move um arquivo ou pasta para .nexora/trash. Devolve o caminho na
// lixeira. Com AllowInternal, apaga de vez algo da pasta interna.
func (w *Workspace) Delete(p string, allowInternal bool) (string, error) {
	p, err := Clean(p)
	if err != nil {
		return "", err
	}
	if p == "." {
		return "", ErrInvalidPath
	}
	if _, err := w.r.Lstat(p); err != nil {
		return "", mapErr(err)
	}
	if isInternal(p) {
		if !allowInternal || p == Internal {
			return "", ErrInternal
		}
		return "", mapErr(w.r.RemoveAll(p))
	}
	if err := w.r.MkdirAll(Internal+"/trash", dirPerm); err != nil {
		return "", mapErr(err)
	}
	dest := path.Join(Internal, "trash", w.stamp()+"-"+strings.ReplaceAll(p, "/", "__"))
	if err := w.r.Rename(p, dest); err != nil {
		return "", mapErr(err)
	}
	return dest, nil
}

func (w *Workspace) snapshot(p string) error {
	data, err := w.r.ReadFile(p)
	if err != nil {
		return mapErr(err)
	}
	dest := path.Join(Internal, "history", p+"."+w.stamp())
	if err := w.r.MkdirAll(path.Dir(dest), dirPerm); err != nil {
		return mapErr(err)
	}
	return mapErr(w.r.WriteFile(dest, data, filePerm))
}

func (w *Workspace) stamp() string { return w.now().UTC().Format("20060102T150405.000000000Z") }

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case strings.Contains(err.Error(), "path escapes from parent"),
		strings.Contains(err.Error(), "escapes"),
		errors.Is(err, fs.ErrInvalid):
		return ErrInvalidPath
	default:
		return err
	}
}
