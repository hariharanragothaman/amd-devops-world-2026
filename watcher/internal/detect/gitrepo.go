package detect

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/go-git/go-git/v5"
	gitconfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"
)

// GitRemote reads branch heads from a Git server, fetching only. Each poll
// asks the server where the branch is; the commit itself is fetched once,
// into memory, when the branch has moved.
type GitRemote struct {
	mu    sync.Mutex
	cache map[string]Revision
}

func (g *GitRemote) Head(ctx context.Context, url, branch, dir string) (Revision, error) {
	remote := git.NewRemote(memory.NewStorage(), &gitconfig.RemoteConfig{Name: "origin", URLs: []string{url}})
	refs, err := remote.ListContext(ctx, &git.ListOptions{})
	if err != nil {
		return Revision{}, err
	}
	branchRef := plumbing.NewBranchReferenceName(branch)
	var head plumbing.Hash
	for _, ref := range refs {
		if ref.Name() == branchRef {
			head = ref.Hash()
		}
	}
	if head.IsZero() {
		return Revision{}, fmt.Errorf("branch %s not found", branch)
	}

	key := url + "#" + branch + "#" + dir
	g.mu.Lock()
	cached, ok := g.cache[key]
	g.mu.Unlock()
	if ok && cached.Hash == head.String() {
		return cached, nil
	}

	repo, err := git.CloneContext(ctx, memory.NewStorage(), nil, &git.CloneOptions{
		URL:           url,
		ReferenceName: branchRef,
		SingleBranch:  true,
		Depth:         1,
		Tags:          git.NoTags,
	})
	if err != nil {
		return Revision{}, fmt.Errorf("fetch %s: %w", branch, err)
	}
	ref, err := repo.Head()
	if err != nil {
		return Revision{}, err
	}
	commit, err := repo.CommitObject(ref.Hash())
	if err != nil {
		return Revision{}, err
	}
	tree, err := commit.Tree()
	if err != nil {
		return Revision{}, err
	}

	subject, _, _ := strings.Cut(commit.Message, "\n")
	rev := Revision{Hash: commit.Hash.String(), Subject: subject, Files: map[string][]byte{}}
	prefix := strings.Trim(dir, "/") + "/"
	err = tree.Files().ForEach(func(f *object.File) error {
		if !strings.HasPrefix(f.Name, prefix) {
			return nil
		}
		content, err := f.Contents()
		if err != nil {
			return err
		}
		rev.Files[f.Name] = []byte(content)
		return nil
	})
	if err != nil {
		return Revision{}, err
	}

	g.mu.Lock()
	if g.cache == nil {
		g.cache = map[string]Revision{}
	}
	g.cache[key] = rev
	g.mu.Unlock()
	return rev, nil
}
