package service

import (
	"context"

	v1 "github.com/flymuxdotdev/suno2api-go/api/iam/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type SystemService struct {
	v1.UnimplementedSystemServiceServer
	updates *biz.SystemUpdateUsecase
}

func NewSystemService(updates *biz.SystemUpdateUsecase) *SystemService {
	return &SystemService{updates: updates}
}

func (s *SystemService) CheckSystemUpdate(ctx context.Context, req *v1.CheckSystemUpdateRequest) (*v1.SystemUpdateInfo, error) {
	info, err := s.updates.CheckUpdate(ctx, req.GetForce())
	if err != nil {
		return nil, err
	}
	out := &v1.SystemUpdateInfo{
		CurrentVersion:  info.CurrentVersion,
		LatestVersion:   info.LatestVersion,
		HasUpdate:       info.HasUpdate,
		BuildChannel:    info.BuildChannel,
		CanSelfUpdate:   info.CanSelfUpdate,
		RestartRequired: info.RestartRequired,
		Cached:          info.Cached,
		Warning:         info.Warning,
		DockerImage:     info.DockerImage,
		McpDockerImage:  info.MCPDockerImage,
	}
	if !info.CheckedAt.IsZero() {
		out.CheckedAt = timestamppb.New(info.CheckedAt)
	}
	if info.Release != nil {
		rel := &v1.ReleaseInfo{
			TagName:    info.Release.TagName,
			Name:       info.Release.Name,
			Body:       info.Release.Body,
			HtmlUrl:    info.Release.HTMLURL,
			Prerelease: info.Release.Prerelease,
		}
		if !info.Release.PublishedAt.IsZero() {
			rel.PublishedAt = timestamppb.New(info.Release.PublishedAt)
		}
		out.Release = rel
	}
	return out, nil
}

func (s *SystemService) ApplySystemUpdate(ctx context.Context, _ *emptypb.Empty) (*v1.SystemUpdateResult, error) {
	res, err := s.updates.ApplyUpdate(ctx)
	if err != nil {
		return nil, err
	}
	return &v1.SystemUpdateResult{
		PreviousVersion:  res.PreviousVersion,
		InstalledVersion: res.InstalledVersion,
		RestartRequired:  res.RestartRequired,
		Message:          res.Message,
	}, nil
}

func (s *SystemService) RestartSystem(ctx context.Context, _ *emptypb.Empty) (*v1.SystemRestartReply, error) {
	if err := s.updates.Restart(ctx); err != nil {
		return nil, err
	}
	return &v1.SystemRestartReply{
		Status:  "restarting",
		Message: "Graceful shutdown scheduled; waiting for active tasks to drain before restart.",
	}, nil
}
