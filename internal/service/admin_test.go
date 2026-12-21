package service

import (
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func TestObjectStorageSettingsReplyIncludesLocalAndCloudPublicFields(t *testing.T) {
	reply := objectStorageSettingsReply(biz.ObjectStorageSettings{
		Provider:            biz.ObjectStorageProviderFilesystem,
		CloudProvider:       biz.ObjectStorageProviderQiniuKodo,
		PublicEndpoint:      "https://local-media.example.com",
		PublicRead:          false,
		LocalDir:            "/data/media",
		LocalPublicEndpoint: "https://local-media.example.com",
		LocalPublicRead:     false,
		CloudPublicEndpoint: "https://cdn.qiniu.example.com",
		CloudPublicRead:     true,
		Bucket:              "qiniu-bkt",
		AccessKey:           "ak",
		SecretKeySet:        true,
	})
	if reply.GetProvider() != biz.ObjectStorageProviderFilesystem ||
		reply.GetCloudProvider() != biz.ObjectStorageProviderQiniuKodo ||
		reply.GetPublicEndpoint() != "https://local-media.example.com" ||
		reply.GetPublicRead() ||
		reply.GetLocalPublicEndpoint() != "https://local-media.example.com" ||
		reply.GetLocalPublicRead() ||
		reply.GetCloudPublicEndpoint() != "https://cdn.qiniu.example.com" ||
		!reply.GetCloudPublicRead() {
		t.Fatalf("unexpected reply: %+v", reply)
	}
}
