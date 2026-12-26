package runner

import (
	"context"
	"fmt"
	"io"
	"path"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/oimiragieo/gotcontext-actions/internal/common"
	checkout "github.com/oimiragieo/gotcontext-actions/internal/common/git"
)

type GoGitActionCacheOfflineMode struct {
	Parent GoGitActionCache
}

func (c GoGitActionCacheOfflineMode) Fetch(ctx context.Context, cacheDir, url, ref, token string) (string, error) {
	logger := common.Logger(ctx)

	gitPath := path.Join(c.Parent.Path, safeFilename(cacheDir)+".git")

	logger.Infof("GoGitActionCacheOfflineMode fetch content %s with ref %s at %s", url, ref, gitPath)

	unlock, err := checkout.LockCheckout(ctx, gitPath)
	if err != nil {
		return "", err
	}
	defer unlock()
	repo, err := git.PlainOpen(gitPath)
	if err != nil {
		return "", fmt.Errorf("action %s@%s is unavailable offline: %w", url, ref, err)
	}
	sha, err := repo.ResolveRevision(plumbing.Revision("refs/action-cache-offline/" + ref))
	if err != nil {
		return "", fmt.Errorf("action %s@%s is unavailable offline: %w", url, ref, err)
	}
	return sha.String(), nil
}

func (c GoGitActionCacheOfflineMode) GetTarArchive(ctx context.Context, cacheDir, sha, includePrefix string) (io.ReadCloser, error) {
	return c.Parent.GetTarArchive(ctx, cacheDir, sha, includePrefix)
}
