package oss

import (
	"context"
	"io"
	"net/url"
	"strings"
	"testing"
)

func TestPutObjectPreservesExactKey(t *testing.T) {
	for _, provider := range []string{"s3", "rustfs", "ali"} {
		t.Run(provider, func(t *testing.T) {
			f, endpoint := newFakeS3(t)
			var s Storage
			switch provider {
			case "s3":
				s = newTestS3Storage(t, endpoint)
			case "rustfs":
				s = newTestRustFSStorage(t, endpoint)
			default:
				s = newTestAliStorage(t, endpoint)
			}
			ctx := context.Background()
			first, e := s.PutObject(ctx, "bucket", "video.mp4", strings.NewReader("old"), 3)
			if e != nil {
				t.Fatal(e)
			}
			second, e := s.PutObject(ctx, "bucket", "//video.mp4", strings.NewReader("new"), 3)
			if e != nil {
				t.Fatal(e)
			}
			r, _, e := s.GetObject(ctx, second)
			if e != nil {
				t.Fatal(e)
			}
			b, e := io.ReadAll(r)
			_ = r.Close()
			if e != nil {
				t.Fatal(e)
			}
			if e := s.DeleteObject(ctx, second); e != nil {
				t.Fatal(e)
			}
			_, oldExists := f.get(first)
			_, newExists := f.get("bucket//video.mp4")

			if !oldExists || newExists || string(b) != "new" || first == second {
				t.Error("URI2 resolved to another object")
			}
		})
	}
}

func TestObjectURLPathRoundTrip(t *testing.T) {
	const base = "https://cdn.example.com/images%2Fraw/?size=m"
	for _, key := range []string{"a#1?.png", "x%20y", "测试 /path +/%", "/video.mp4"} {
		raw, err := buildObjectURL(base, "bucket/"+key)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(raw)
		if err != nil || u.Path != "/images/raw/bucket/"+key || u.RawQuery != "size=m" || u.Fragment != "" || !strings.HasPrefix(u.EscapedPath(), "/images%2Fraw/") {
			t.Fatalf("对象路径未保真 key=%q url=%q err=%v", key, raw, err)
		}
	}
}
