// Package cli runs management commands against the same authenticated site as teachers.
package cli

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type client struct {
	http       *http.Client
	base, csrf string
}

func login(ctx context.Context) (*client, error) {
	base := strings.TrimSuffix(os.Getenv("CAMP_URL"), "/")
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return nil, errors.New("请设置 CAMP_URL 为站点根地址，例如 https://camp.example.org")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost")) {
		return nil, errors.New("除本机回环地址外，CAMP_URL 必须使用 HTTPS")
	}
	user, password := os.Getenv("CAMP_USERNAME"), os.Getenv("CAMP_PASSWORD")
	if user == "" || password == "" {
		return nil, errors.New("请设置 CAMP_USERNAME 和 CAMP_PASSWORD，使用与网页相同的账号")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c := &client{base: base, http: &http.Client{Jar: jar, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	var form struct{ CSRF string }
	if err := c.json(ctx, "/admin/login", nil, &form); err != nil {
		return nil, err
	}
	if form.CSRF == "" {
		return nil, errors.New("登录页未提供表单令牌，请检查站点版本")
	}
	c.csrf = form.CSRF
	if _, err := c.submit(ctx, "/admin/login", url.Values{"username": {user}, "password": {password}}); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *client) request(ctx context.Context, path string, form url.Values, want int) (*http.Response, error) {
	method := http.MethodGet
	var body io.Reader
	if form != nil {
		method = http.MethodPost
		form.Set("csrf", c.csrf)
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == want {
		return resp, nil
	}
	defer resp.Body.Close()
	var failure struct{ Error string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&failure)
	if failure.Error == "" && resp.StatusCode == 401 {
		failure.Error = "请检查登录账号和密码"
	}
	return nil, fmt.Errorf("%s %s", resp.Status, failure.Error)
}

func (c *client) json(ctx context.Context, path string, form url.Values, result any) error {
	resp, err := c.request(ctx, path, form, http.StatusOK)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		return errors.New("站点未提供 JSON 响应，请检查服务版本")
	}
	return json.NewDecoder(resp.Body).Decode(result)
}

func (c *client) submit(ctx context.Context, path string, form url.Values) (string, error) {
	resp, err := c.request(ctx, path, form, http.StatusSeeOther)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	return resp.Header.Get("Location"), nil
}

// Publish a complete archive only. Do not clobber an existing student export.
func (c *client) download(ctx context.Context, path, dest string) error {
	if _, err := os.Lstat(dest); err == nil {
		return errors.New("文件已存在，请换一个输出路径")
	} else if !os.IsNotExist(err) {
		return err
	}
	c.http.Timeout = 30 * time.Minute
	resp, err := c.request(ctx, path, nil, http.StatusOK)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "application/zip" {
		return errors.New("未收到 ZIP 文件")
	}
	f, err := os.CreateTemp(filepath.Dir(dest), ".camp-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, resp.Body)
	if err == nil {
		_, err = zip.NewReader(f, n)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Link(f.Name(), dest)
}
