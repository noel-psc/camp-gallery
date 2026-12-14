//go:build production

package main

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	dns "github.com/alibabacloud-go/alidns-20150109/v4/client"
	cas "github.com/alibabacloud-go/cas-20200407/v2/client"
	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
	"github.com/aliyun/fc-runtime-go-sdk/fc"
	"github.com/aliyun/fc-runtime-go-sdk/fccontext"
)

const (
	productionDirectory = "https://acme-v02.api.letsencrypt.org/directory"
	stateBucket         = "noel-camp-assets"
	stateKey            = "cert-renewal/camp.json"
)

var hosts = []string{"media.camp.noel-psc.cn", "assets.camp.noel-psc.cn"}

func main() { fc.Start(renew) }

// State stores no private key. CAS retains the issued key for both deployments.
type state struct {
	ID                                   int64
	Fingerprint                          string
	Expires, RenewAt, Attempt, Submitted time.Time
	Job                                  int64
	Attempts                             int
}

func fingerprint(c *x509.Certificate) string { return fmt.Sprintf("%x", sha256.Sum256(c.Raw)) }
func (s state) decision(now time.Time, matched, auto bool) string {
	if s.ID == 0 || !now.Before(s.RenewAt) {
		// A failed upload must not silently consume another certificate on each retry.
		if now.Before(s.Attempt.Add(36 * time.Hour)) {
			return "cooldown"
		}
		return "issue"
	}
	if matched {
		return "verified"
	}
	if !auto {
		return "manual-bind"
	}
	if now.Before(s.Submitted.Add(48 * time.Hour)) {
		return "pending"
	}
	if s.Attempts >= 3 {
		return "blocked"
	}
	return "deploy"
}
func load(ctx context.Context, o *oss.Client) (state, error) {
	r, err := o.GetObject(ctx, &oss.GetObjectRequest{Bucket: new(stateBucket), Key: new(stateKey)})
	if err != nil {
		var e *oss.ServiceError
		if errors.As(err, &e) && e.StatusCode == 404 && e.Code == "NoSuchKey" {
			return state{}, nil
		}
		return state{}, errors.New("无法读取续期状态")
	}
	defer r.Body.Close()
	var s state
	if json.NewDecoder(r.Body).Decode(&s) != nil || s.Attempt.IsZero() || s.ID != 0 && (len(s.Fingerprint) != 64 || s.RenewAt.IsZero() || !s.RenewAt.Before(s.Expires)) {
		return state{}, errors.New("续期状态无效，已停止")
	}
	return s, nil
}
func (s state) persist(ctx context.Context, o *oss.Client) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = o.PutObject(ctx, &oss.PutObjectRequest{Bucket: new(stateBucket), Key: new(stateKey), Body: bytes.NewReader(b)})
	if err != nil {
		return errors.New("无法保存续期状态，请核对 CAS 和状态文件后再运行")
	}
	return nil
}
func probe(ctx context.Context, host string) (string, error) {
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}
	conn, err := d.DialContext(ctx, "tcp", host+":443")
	if err != nil {
		var invalid *tls.CertificateVerificationError
		if errors.As(err, &invalid) {
			return "", nil
		}
		return "", fmt.Errorf("%s 连接失败，未部署", host)
	}
	defer conn.Close()
	return fingerprint(conn.(*tls.Conn).ConnectionState().PeerCertificates[0]), nil
}
func upload(api *cas.Client, s *state, chain [][]byte, key *rsa.PrivateKey) error {
	pool := x509.NewCertPool()
	var cert bytes.Buffer
	var leaf *x509.Certificate
	for i, der := range chain {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return err
		}
		if i == 0 {
			leaf = c
		} else {
			pool.AddCert(c)
		}
		pem.Encode(&cert, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: hosts[0], Intermediates: pool}); err != nil {
		return errors.New("正式证书链验证失败")
	}
	fp := fingerprint(leaf)
	private := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	r, err := api.UploadUserCertificate(&cas.UploadUserCertificateRequest{Name: new("camp-" + fp[:24]), Key: new(string(private)), Cert: new(cert.String())})
	if err != nil || r == nil || r.Body == nil || r.Body.CertId == nil || *r.Body.CertId <= 0 {
		return errors.New("CAS 上传失败，请检查证书列表和上传权限")
	}
	*s = state{ID: *r.Body.CertId, Fingerprint: fp, Expires: leaf.NotAfter, RenewAt: leaf.NotAfter.Add(-leaf.NotAfter.Sub(leaf.NotBefore) / 3), Attempt: s.Attempt}
	return nil
}
func startDeployment(id int64, update func(*cas.UpdateDeploymentJobStatusRequest) (*cas.UpdateDeploymentJobStatusResponse, error)) error {
	res, err := update(&cas.UpdateDeploymentJobStatusRequest{JobId: &id, Status: new("pending")})
	if err != nil || res == nil || res.Body == nil || res.Body.RequestId == nil || *res.Body.RequestId == "" {
		return fmt.Errorf("CAS 任务 %d 未确认进入待执行状态，请检查任务记录和状态更新权限", id)
	}
	return nil
}

func (s state) report(mode, status string) (string, error) {
	if mode == "notify" && status == "manual-bind" {
		return "", fmt.Errorf("证书 %d 已上传，请在 OSS 为 %s 绑定并再次验证", s.ID, strings.Join(hosts, "、"))
	}
	if status == "pending" && time.Since(s.Submitted) > time.Hour {
		return "", fmt.Errorf("部署超过一小时仍未通过双域名验证，请检查 CAS 任务 %d", s.Job)
	}
	return fmt.Sprintf("%s cert=%d expires=%s job=%d", status, s.ID, s.Expires.UTC().Format(time.RFC3339), s.Job), nil
}

func renew(ctx context.Context, _ json.RawMessage) (string, error) {
	mode := os.Getenv("CERT_MODE")
	if mode != "bootstrap" && mode != "auto" && mode != "notify" || os.Getenv("ACME_ACCEPT_TERMS") != "yes" {
		return "", errors.New("未设置签发模式或未同意正式条款")
	}
	ids, contact := os.Getenv("CAS_RESOURCE_IDS"), os.Getenv("CAS_CONTACT_ID")
	if mode == "auto" && (!regexp.MustCompile(`^[1-9][0-9]*,[1-9][0-9]*$`).MatchString(ids) || strings.Split(ids, ",")[0] == strings.Split(ids, ",")[1] || !regexp.MustCompile(`^[1-9][0-9]*$`).MatchString(contact)) {
		return "", errors.New("需要两个不同的 CAS 资源 ID 和一个联系人 ID")
	}
	f, ok := fccontext.FromContext(ctx)
	if !ok || f.Credentials.SecurityToken == "" {
		return "", errors.New("缺少函数角色")
	}
	c := f.Credentials
	config := func(endpoint string) *openapi.Config {
		return &openapi.Config{AccessKeyId: &c.AccessKeyId, AccessKeySecret: &c.AccessKeySecret, SecurityToken: &c.SecurityToken, Endpoint: &endpoint, ReadTimeout: new(15000), ConnectTimeout: new(5000)}
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Minute)
	defer cancel()
	o := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithUseInternalEndpoint(true).WithCredentialsProvider(credentials.NewStaticCredentialsProvider(c.AccessKeyId, c.AccessKeySecret, c.SecurityToken)))
	s, err := load(ctx, o)
	if err != nil {
		return "", err
	}
	matched := s.ID != 0
	for _, host := range hosts {
		fp, err := probe(ctx, host)
		if err != nil {
			return "", err
		}
		matched = matched && fp == s.Fingerprint
	}
	api, err := cas.NewClient(config("cas.aliyuncs.com"))
	if err != nil {
		return "", errors.New("CAS 初始化失败")
	}
	status := s.decision(time.Now(), matched, mode == "auto")
	if status == "cooldown" {
		return "", errors.New("签发冷却中，请检查上次失败")
	}
	if status == "issue" {
		if mode != "bootstrap" && s.ID == 0 {
			return "", errors.New("缺少首次绑定状态，禁止自动签发")
		}
		d, err := dns.NewClient(config("alidns.aliyuncs.com"))
		if err != nil {
			return "", errors.New("DNS 初始化失败")
		}
		s.Attempt = time.Now()
		if err = s.persist(ctx, o); err != nil {
			return "", err
		}
		err = issue(ctx, d, productionDirectory, func(chain [][]byte, key *rsa.PrivateKey) error { return upload(api, &s, chain, key) })
		if err != nil {
			return "", err
		}
		if err = s.persist(ctx, o); err != nil {
			return "", err
		}
		status = s.decision(time.Now(), false, mode == "auto")
	}
	if status == "blocked" {
		return "", errors.New("部署三次仍未验证，请人工检查")
	}
	if status == "deploy" {
		s.Attempts++
		s.Submitted = time.Now()
		s.Job = 0
		if err = s.persist(ctx, o); err != nil {
			return "", err
		}
		result, err := api.CreateDeploymentJob(&cas.CreateDeploymentJobRequest{Name: new(fmt.Sprintf("camp-%d-%d", s.ID, s.Submitted.Unix())), JobType: new("user"), CertIds: new(strconv.FormatInt(s.ID, 10)), ResourceIds: &ids, ContactIds: &contact})
		if err != nil || result == nil || result.Body == nil || result.Body.JobId == nil || *result.Body.JobId <= 0 {
			return "", errors.New("CAS 部署请求未确认，请检查任务记录与部署授权")
		}
		s.Job = *result.Body.JobId
		if err = s.persist(ctx, o); err != nil {
			return "", err
		}
		if err := startDeployment(s.Job, api.UpdateDeploymentJobStatus); err != nil {
			return "", err
		}
		status = "pending"
	}
	return s.report(mode, status)
}
