package main

// A minimal Docker Engine API client: only the calls the updater needs, with
// container and image configuration kept as raw JSON maps so fields this
// program does not know about pass through a recreate unchanged.

import (
	"bufio"
	"bytes"
	"context"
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

// apiVersion is the Engine API version used for every call. 1.44 (Docker 25)
// is the first that accepts several networks when creating a container.
const apiVersion = "v1.44"

// Engine is the part of the Docker API the updater uses. The real client
// talks HTTP; tests use an in-memory fake.
type Engine interface {
	ListContainers(ctx context.Context, label string) ([]ContainerSummary, error)
	InspectContainer(ctx context.Context, id string) (*ContainerJSON, error)
	InspectImage(ctx context.Context, ref string) (*ImageJSON, error)
	Pull(ctx context.Context, ref string) error
	Stop(ctx context.Context, id string, timeoutSeconds int) error
	Rename(ctx context.Context, id, name string) error
	Create(ctx context.Context, name string, body CreateBody) (string, error)
	Start(ctx context.Context, id string) error
	Remove(ctx context.Context, id string) error
	RemoveImage(ctx context.Context, id string) error
}

type ContainerSummary struct {
	ID     string            `json:"Id"`
	Names  []string          `json:"Names"`
	Labels map[string]string `json:"Labels"`
}

type ContainerJSON struct {
	ID              string         `json:"Id"`
	Name            string         `json:"Name"`
	Image           string         `json:"Image"` // the image ID it runs
	Config          map[string]any `json:"Config"`
	HostConfig      map[string]any `json:"HostConfig"`
	State           State          `json:"State"`
	NetworkSettings struct {
		Networks map[string]map[string]any `json:"Networks"`
	} `json:"NetworkSettings"`
}

type State struct {
	Running  bool    `json:"Running"`
	ExitCode int     `json:"ExitCode"`
	Health   *Health `json:"Health"`
}

type Health struct {
	Status string `json:"Status"` // starting, healthy or unhealthy
}

type ImageJSON struct {
	ID     string         `json:"Id"`
	Config map[string]any `json:"Config"`
}

type CreateBody struct {
	Config          map[string]any
	HostConfig      map[string]any
	EndpointsConfig map[string]map[string]any
}

// MarshalJSON flattens Config into the body, as the create endpoint expects.
func (b CreateBody) MarshalJSON() ([]byte, error) {
	m := map[string]any{}
	for k, v := range b.Config {
		m[k] = v
	}
	m["HostConfig"] = b.HostConfig
	if len(b.EndpointsConfig) > 0 {
		m["NetworkingConfig"] = map[string]any{"EndpointsConfig": b.EndpointsConfig}
	}
	return json.Marshal(m)
}

// ErrNotFound is returned for a 404 from the Engine.
var ErrNotFound = errors.New("not found")

type Client struct {
	http *http.Client
	base string
	auth *Auth
}

// NewClient connects to DOCKER_HOST: unix:///path, tcp://host:port or http://host:port.
func NewClient(host string, auth *Auth) (*Client, error) {
	u, err := url.Parse(host)
	if err != nil {
		return nil, fmt.Errorf("invalid DOCKER_HOST %q: %w", host, err)
	}
	c := &Client{auth: auth}
	switch u.Scheme {
	case "unix":
		path := u.Path
		c.http = &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", path)
			},
		}}
		c.base = "http://docker"
	case "tcp", "http":
		c.http = &http.Client{}
		c.base = "http://" + u.Host
	default:
		return nil, fmt.Errorf("unsupported DOCKER_HOST scheme %q (use unix:// or tcp://)", u.Scheme)
	}
	return c, nil
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, hdr http.Header, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	u := c.base + "/" + apiVersion + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, r)
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		defer resp.Body.Close()
		var e struct {
			Message string `json:"message"`
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = json.Unmarshal(b, &e)
		if e.Message == "" {
			e.Message = strings.TrimSpace(string(b))
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%s %s: %w: %s", method, path, ErrNotFound, e.Message)
		}
		return nil, fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, e.Message)
	}
	return resp, nil
}

func (c *Client) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	resp, err := c.do(ctx, method, path, q, nil, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ListContainers lists the running containers with this label key, or all
// running containers for "".
func (c *Client) ListContainers(ctx context.Context, label string) ([]ContainerSummary, error) {
	q := url.Values{}
	if label != "" {
		f, _ := json.Marshal(map[string][]string{"label": {label}})
		q.Set("filters", string(f))
	}
	var out []ContainerSummary
	err := c.call(ctx, http.MethodGet, "/containers/json", q, nil, &out)
	return out, err
}

func (c *Client) InspectContainer(ctx context.Context, id string) (*ContainerJSON, error) {
	var out ContainerJSON
	if err := c.call(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) InspectImage(ctx context.Context, ref string) (*ImageJSON, error) {
	var out ImageJSON
	if err := c.call(ctx, http.MethodGet, "/images/"+ref+"/json", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Pull pulls ref. The Engine streams progress as JSON lines and reports a
// failure in that stream, not in the status code.
func (c *Client) Pull(ctx context.Context, ref string) error {
	r, err := ParseRef(ref)
	if err != nil {
		return err
	}
	hdr := http.Header{}
	if a := c.auth.Header(r.Registry()); a != "" {
		hdr.Set("X-Registry-Auth", a)
	}
	resp, err := c.do(ctx, http.MethodPost, "/images/create", url.Values{"fromImage": {r.Name}, "tag": {r.Tag}}, hdr, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var line struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &line) == nil && line.Error != "" {
			return fmt.Errorf("pull %s: %s", ref, line.Error)
		}
	}
	return sc.Err()
}

func (c *Client) Stop(ctx context.Context, id string, timeoutSeconds int) error {
	// Give the Engine the stop timeout plus a margin before giving up on the call.
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds+30)*time.Second)
	defer cancel()
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/stop", url.Values{"t": {fmt.Sprint(timeoutSeconds)}}, nil, nil)
}

func (c *Client) Rename(ctx context.Context, id, name string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/rename", url.Values{"name": {name}}, nil, nil)
}

func (c *Client) Create(ctx context.Context, name string, body CreateBody) (string, error) {
	var out struct {
		ID string `json:"Id"`
	}
	err := c.call(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body, &out)
	return out.ID, err
}

func (c *Client) Start(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil, nil, nil)
}

func (c *Client) Remove(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id), url.Values{"force": {"true"}}, nil, nil)
}

func (c *Client) RemoveImage(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/images/"+url.PathEscape(id), nil, nil, nil)
}
