// Command certcheck defaults to staging. The production build has a separate entry point.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"net"
	"slices"
	"time"

	dns "github.com/alibabacloud-go/alidns-20150109/v4/client"
	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	"github.com/aliyun/fc-runtime-go-sdk/fccontext"
	"golang.org/x/crypto/acme"
)

const (
	zone      = "acme-camp.noel-psc.cn"
	challenge = "_acme-challenge.camp.noel-psc.cn."
	wildcard  = "*.camp.noel-psc.cn"
	directory = "https://acme-staging-v02.api.letsencrypt.org/directory"
)

type event struct {
	Agree bool `json:"agreeStagingTerms"`
}

func handle(ctx context.Context, e event) (string, error) {
	if !e.Agree {
		return "", errors.New("请先阅读并同意 Let's Encrypt 测试签发条款")
	}
	f, ok := fccontext.FromContext(ctx)
	if !ok || f.Credentials.SecurityToken == "" {
		return "", errors.New("缺少 FC 函数角色临时凭证")
	}
	c := f.Credentials
	d, err := dns.NewClient(&openapi.Config{AccessKeyId: &c.AccessKeyId, AccessKeySecret: &c.AccessKeySecret, SecurityToken: &c.SecurityToken, Endpoint: new("alidns.aliyuncs.com"), ReadTimeout: new(10000), ConnectTimeout: new(5000)})
	if err != nil {
		return "", errors.New("初始化云解析失败")
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Minute)
	defer cancel()
	if err := issue(ctx, d, directory, nil); err != nil {
		return "", err
	}
	return "staging-ok: " + wildcard + "; TXT removed; not deployed", nil
}

type records interface {
	AddDomainRecord(*dns.AddDomainRecordRequest) (*dns.AddDomainRecordResponse, error)
	DeleteDomainRecord(*dns.DeleteDomainRecordRequest) (*dns.DeleteDomainRecordResponse, error)
}

func withTXT(d records, value string, validate func() error) (err error) {
	r, err := d.AddDomainRecord(&dns.AddDomainRecordRequest{DomainName: new(zone), RR: new("@"), Type: new("TXT"), Value: &value, TTL: new(int64(600))})
	if err != nil || r == nil || r.Body == nil || r.Body.RecordId == nil {
		return errors.New("新增验证 TXT 失败，请检查函数角色、验证区及是否有残留记录")
	}
	defer func() {
		if _, e := d.DeleteDomainRecord(&dns.DeleteDomainRecordRequest{RecordId: r.Body.RecordId}); e != nil {
			err = errors.Join(err, errors.New("清理 TXT 失败，请检查独立验证区"))
		}
	}()
	return validate()
}

type acceptChain func([][]byte, *rsa.PrivateKey) error

func issue(ctx context.Context, d records, endpoint string, save acceptChain) error {
	account, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	client := &acme.Client{Key: account, DirectoryURL: endpoint}
	if _, err = client.Register(ctx, &acme.Account{}, acme.AcceptTOS); err != nil {
		return errors.New("CA 注册失败，请检查公网连接或签发限制")
	}
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(wildcard))
	if err != nil || len(order.AuthzURLs) != 1 {
		return errors.New("创建通配符订单失败")
	}
	url := order.AuthzURLs[0]
	auth, err := client.GetAuthorization(ctx, url)
	if err != nil {
		return errors.New("读取验证要求失败")
	}
	for _, ch := range auth.Challenges {
		if ch.Type != "dns-01" {
			continue
		}
		value, err := client.DNS01ChallengeRecord(ch.Token)
		if err != nil {
			return errors.New("生成验证值失败")
		}
		err = withTXT(d, value, func() error {
			for {
				values, err := net.DefaultResolver.LookupTXT(ctx, challenge)
				if err == nil && slices.Contains(values, value) {
					break
				}
				select {
				case <-ctx.Done():
					return errors.New("等待 CNAME 委托的 TXT 生效超时")
				case <-time.After(10 * time.Second):
				}
			}
			if _, err := client.Accept(ctx, ch); err != nil {
				return errors.New("提交 DNS 验证失败")
			}
			if _, err := client.WaitAuthorization(ctx, url); err != nil {
				return errors.New("CA 未通过 DNS 验证")
			}
			return nil
		})
		if err != nil {
			return err
		}
		return finalize(ctx, client, order.URI, save)
	}
	return errors.New("订单缺少 DNS 验证")
}
func finalize(ctx context.Context, c *acme.Client, uri string, save acceptChain) error {
	order, err := c.WaitOrder(ctx, uri)
	if err != nil {
		return errors.New("订单未就绪")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{wildcard}}, key)
	if err != nil {
		return err
	}
	chain, _, err := c.CreateCertFromOrder(ctx, order, csr, true)
	if err != nil || len(chain) == 0 {
		return errors.New("证书签发失败")
	}
	leaf, err := x509.ParseCertificate(chain[0])
	if err != nil || !key.PublicKey.Equal(leaf.PublicKey) || !slices.Equal(leaf.DNSNames, []string{wildcard}) || leaf.VerifyHostname("media.camp.noel-psc.cn") != nil || leaf.VerifyHostname("assets.camp.noel-psc.cn") != nil {
		return errors.New("证书域名或公钥不匹配")
	}
	if save != nil {
		return save(chain, key)
	}
	return nil
}
