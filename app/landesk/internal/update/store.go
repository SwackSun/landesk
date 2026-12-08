package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const origin = "https://cpz.firmiss.com"
const name = "landesk-win-x64"
const system = "windows-11-amd64"
const maxPackageSize = 128 << 20

type Release struct {
	Owner       string
	Name        string
	System      string
	Version     string
	DownloadURL string `json:"download_url"`
	Size        int64
	SHA256      string
	Available   *bool `json:"update_available"`
}

func storeURL(u *url.URL) bool {
	return u.Scheme == "https" && u.Host == "cpz.firmiss.com" && u.User == nil && u.Fragment == ""
}

var client = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if !storeURL(req.URL) || len(via) >= 5 {
			return errors.New("商店重定向地址无效")
		}
		return nil
	},
}

func get(ctx context.Context, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil || !storeURL(req.URL) {
		return nil, errors.New("商店地址无效")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("无法连接 CPZ 商店，请稍后重试")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, errors.New("商店暂未提供此 Windows 发行包")
		}
		return nil, fmt.Errorf("商店返回 HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

// Windows Installer compares three numeric fields (8, 8 and 16 bits).
func msiVersion(s string) (uint64, error) {
	fields := strings.Split(s, ".")
	if len(fields) == 3 {
		var version uint64
		for i, bits := range []int{8, 8, 16} {
			v, err := strconv.ParseUint(fields[i], 10, bits)
			if err != nil || strconv.FormatUint(v, 10) != fields[i] {
				return 0, errors.New("商店版本与 MSI 版本格式不符")
			}
			version = version<<bits | v
		}
		return version, nil
	}
	return 0, errors.New("商店版本与 MSI 版本格式不符")
}

func Check(ctx context.Context, current string) (*Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q := url.Values{"system": {system}, "current_semver": {current}}
	resp, err := get(ctx, origin+"/api/v1/packages/"+name+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	var release Release
	if err != nil || len(data) > 65536 || json.Unmarshal(data, &release) != nil {
		return nil, errors.New("无法读取商店版本信息")
	}
	if release.Owner != "swacksun" || release.Name != name || release.System != system {
		return nil, errors.New("商店发行包身份不符")
	}
	if release.Available != nil && !*release.Available {
		return nil, nil
	}
	local, err := msiVersion(current)
	if err != nil {
		return nil, err
	}
	remote, err := msiVersion(release.Version)
	if err != nil {
		return nil, err
	}
	if remote <= local {
		return nil, nil
	}
	u, err := url.Parse(release.DownloadURL)
	digest, hashErr := hex.DecodeString(release.SHA256)
	if err != nil || !storeURL(u) || hashErr != nil || len(digest) != sha256.Size || release.Size <= 0 || release.Size > maxPackageSize {
		return nil, errors.New("商店安装包地址、大小或摘要无效")
	}
	return &release, nil
}

type Progress struct {
	Received, Total int64
	BytesPerSecond  float64
}

type transferCount struct{ atomic.Int64 }

func (c *transferCount) Write(p []byte) (int, error) {
	c.Add(int64(len(p)))
	return len(p), nil
}

func formatBytes(n float64) string {
	switch {
	case n >= 1e6:
		return fmt.Sprintf("%.2f MB", n/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1f kB", n/1e3)
	default:
		return fmt.Sprintf("%.0f B", n)
	}
}

func (p Progress) String() string {
	return fmt.Sprintf("%d%%　%s / %s　%s/s", p.Received*100/p.Total,
		formatBytes(float64(p.Received)), formatBytes(float64(p.Total)), formatBytes(p.BytesPerSecond))
}

func (r Release) Download(ctx context.Context, dest io.Writer, report func(Progress)) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	report(Progress{Total: r.Size})
	resp, err := get(ctx, r.DownloadURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != r.Size {
		return errors.New("安装包大小不符")
	}
	hash := sha256.New()
	var received transferCount
	done := make(chan error, 1)
	started := time.Now()
	go func() {
		_, err := io.Copy(io.MultiWriter(dest, hash, &received), io.LimitReader(resp.Body, r.Size+1))
		done <- err
	}()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	last, lastBytes := started, int64(0)
	for {
		select {
		case <-ticker.C:
			now := time.Now()
			n := min(received.Load(), r.Size)
			report(Progress{n, r.Size, float64(n-lastBytes) / now.Sub(last).Seconds()})
			last, lastBytes = now, n
		case err := <-done:
			if err != nil {
				return errors.New("安装包下载中断，请重试")
			}
			if received.Load() != r.Size || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), r.SHA256) {
				return errors.New("安装包完整性校验失败")
			}
			report(Progress{r.Size, r.Size, float64(r.Size) / time.Since(started).Seconds()})
			return nil
		}
	}
}
