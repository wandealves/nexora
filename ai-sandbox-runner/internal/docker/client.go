// Package docker fala com a API do Docker Engine pelo socket Unix, só com
// as poucas chamadas que o sandbox usa. Sem SDK: menos dependências num
// serviço que tem poder de root no host.
package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Versão mínima da API: mounts de volume com subpath (Docker 26+).
const APIVersion = "v1.45"

var ErrNotFound = errors.New("docker: não encontrado")

type Client struct {
	http *http.Client
}

func New(socket string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns:    8,
		IdleConnTimeout: 30 * time.Second,
	}
	return &Client{http: &http.Client{Transport: tr}}
}

type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string { return fmt.Sprintf("docker: %d %s", e.Status, e.Message) }

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	u := "http://docker/" + APIVersion + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode >= 300 {
		var m struct {
			Message string `json:"message"`
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = json.Unmarshal(raw, &m)
		return &apiError{Status: resp.StatusCode, Message: m.Message}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Ping confere o acesso ao daemon.
func (c *Client) Ping(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/_ping", nil, nil, nil)
}

// Runtimes lista os runtimes OCI do daemon (ex.: runc, runsc).
func (c *Client) Runtimes(ctx context.Context) ([]string, error) {
	var info struct {
		Runtimes map[string]json.RawMessage `json:"Runtimes"`
	}
	if err := c.do(ctx, http.MethodGet, "/info", nil, nil, &info); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(info.Runtimes))
	for name := range info.Runtimes {
		out = append(out, name)
	}
	return out, nil
}

// ImageExists diz se a imagem está no daemon (o runner nunca baixa imagens).
func (c *Client) ImageExists(ctx context.Context, image string) (bool, error) {
	err := c.do(ctx, http.MethodGet, "/images/"+url.PathEscape(image)+"/json", nil, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Mount é um volume ou bind montado no contêiner.
type Mount struct {
	Type          string         `json:"Type"` // volume | bind
	Source        string         `json:"Source"`
	Target        string         `json:"Target"`
	ReadOnly      bool           `json:"ReadOnly,omitempty"`
	VolumeOptions *VolumeOptions `json:"VolumeOptions,omitempty"`
}

type VolumeOptions struct {
	NoCopy  bool   `json:"NoCopy,omitempty"`
	Subpath string `json:"Subpath,omitempty"`
}

type Ulimit struct {
	Name string `json:"Name"`
	Soft int64  `json:"Soft"`
	Hard int64  `json:"Hard"`
}

type HostConfig struct {
	NetworkMode    string            `json:"NetworkMode"`
	ReadonlyRootfs bool              `json:"ReadonlyRootfs"`
	CapDrop        []string          `json:"CapDrop"`
	SecurityOpt    []string          `json:"SecurityOpt"`
	PidsLimit      int64             `json:"PidsLimit"`
	Memory         int64             `json:"Memory"`
	MemorySwap     int64             `json:"MemorySwap"`
	NanoCPUs       int64             `json:"NanoCpus"`
	Tmpfs          map[string]string `json:"Tmpfs"`
	Mounts         []Mount           `json:"Mounts"`
	Runtime        string            `json:"Runtime,omitempty"`
	Init           bool              `json:"Init"`
	Ulimits        []Ulimit          `json:"Ulimits"`
	LogConfig      map[string]any    `json:"LogConfig"`
}

type ContainerConfig struct {
	Image           string            `json:"Image"`
	Cmd             []string          `json:"Cmd"`
	Entrypoint      []string          `json:"Entrypoint"`
	WorkingDir      string            `json:"WorkingDir"`
	User            string            `json:"User"`
	Env             []string          `json:"Env"`
	Labels          map[string]string `json:"Labels"`
	NetworkDisabled bool              `json:"NetworkDisabled"`
	StopTimeout     int               `json:"StopTimeout"`
	HostConfig      HostConfig        `json:"HostConfig"`
}

func (c *Client) Create(ctx context.Context, name string, cfg ContainerConfig) (string, error) {
	var out struct {
		ID string `json:"Id"`
	}
	err := c.do(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, cfg, &out)
	return out.ID, err
}

func (c *Client) Start(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/containers/"+id+"/start", nil, nil, nil)
}

// Wait espera o contêiner parar e devolve o código de saída.
func (c *Client) Wait(ctx context.Context, id string) (int, error) {
	var out struct {
		StatusCode int `json:"StatusCode"`
	}
	err := c.do(ctx, http.MethodPost, "/containers/"+id+"/wait", url.Values{"condition": {"not-running"}}, nil, &out)
	return out.StatusCode, err
}

func (c *Client) Kill(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/containers/"+id+"/kill", nil, nil, nil)
}

func (c *Client) Remove(ctx context.Context, id string) error {
	err := c.do(ctx, http.MethodDelete, "/containers/"+id, url.Values{"force": {"1"}, "v": {"1"}}, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Logs devolve stdout e stderr (até limit bytes cada) de um contêiner sem TTY.
func (c *Client) Logs(ctx context.Context, id string, limit int) (stdout, stderr []byte, truncated bool, err error) {
	u := "http://docker/" + APIVersion + "/containers/" + id + "/logs?stdout=1&stderr=1"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, false, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, nil, false, &apiError{Status: resp.StatusCode}
	}
	return Demux(resp.Body, limit)
}

// Demux separa o fluxo multiplexado do Docker (cabeçalho de 8 bytes por
// quadro: tipo, 3 zeros, tamanho big-endian).
func Demux(r io.Reader, limit int) (stdout, stderr []byte, truncated bool, err error) {
	var out, errb bytes.Buffer
	header := make([]byte, 8)
	for {
		if _, err := io.ReadFull(r, header); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return out.Bytes(), errb.Bytes(), truncated, nil
			}
			return out.Bytes(), errb.Bytes(), truncated, err
		}
		size := int64(binary.BigEndian.Uint32(header[4:]))
		dst := &out
		if header[0] == 2 {
			dst = &errb
		}
		room := int64(limit - dst.Len())
		if room < 0 {
			room = 0
		}
		take := min(size, room)
		if take < size {
			truncated = true
		}
		if _, err := io.CopyN(dst, r, take); err != nil {
			return out.Bytes(), errb.Bytes(), truncated, nil
		}
		if _, err := io.CopyN(io.Discard, r, size-take); err != nil {
			return out.Bytes(), errb.Bytes(), truncated, nil
		}
	}
}

// Summary é um contêiner na listagem.
type Summary struct {
	ID      string            `json:"Id"`
	Created int64             `json:"Created"`
	Labels  map[string]string `json:"Labels"`
}

// ListByLabel lista contêineres (inclusive parados) com o rótulo dado.
func (c *Client) ListByLabel(ctx context.Context, label string) ([]Summary, error) {
	filters, _ := json.Marshal(map[string][]string{"label": {label}})
	var out []Summary
	err := c.do(ctx, http.MethodGet, "/containers/json", url.Values{"all": {"1"}, "filters": {string(filters)}}, nil, &out)
	return out, err
}

// IsConflict diz se o erro é de nome ou estado em conflito.
func IsConflict(err error) bool {
	var e *apiError
	return errors.As(err, &e) && e.Status == http.StatusConflict
}

// Message devolve a mensagem do daemon, sem o prefixo.
func Message(err error) string {
	var e *apiError
	if errors.As(err, &e) {
		return strings.TrimSpace(e.Message)
	}
	return err.Error()
}
