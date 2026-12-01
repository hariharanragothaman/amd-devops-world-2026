// config-syncer is a deliberately ordinary GitOps controller. Every couple of
// seconds it asks Git where the branch is; when the branch has moved it
// fetches that commit and applies the ConfigMaps under one directory.
//
// It carries one demo fault. A manifest annotated shop.example.com/fault=hang
// makes the render step block forever, standing in for a template plugin or a
// remote base that is fetched without a timeout. The sync loop stops, the
// probes stay green, and the cluster stays at the previous commit while Git
// moves on.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/go-git/go-git/v5"
	gitconfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	"github.com/hariharanragothaman/amd-devops-world-2026/workers/internal/health"
)

const (
	fieldManager    = "config-syncer"
	faultAnnotation = "shop.example.com/fault"
	gitTimeout      = 10 * time.Second
)

type syncer struct {
	client    kubernetes.Interface
	repoURL   string
	branch    string
	dir       string
	namespace string
}

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)

	s := &syncer{
		repoURL:   envOr("REPO_URL", "git://git.source.svc/shop-config.git"),
		branch:    envOr("BRANCH", "main"),
		dir:       strings.Trim(envOr("REPO_PATH", "flags"), "/"),
		namespace: envOr("POD_NAMESPACE", "default"),
	}
	interval, err := time.ParseDuration(envOr("INTERVAL", "2s"))
	if err != nil {
		log.Fatalf("syncer: INTERVAL: %v", err)
	}

	cfg, err := rest.InClusterConfig()
	if err != nil {
		log.Fatalf("syncer: kube config: %v", err)
	}
	s.client, err = kubernetes.NewForConfig(cfg)
	if err != nil {
		log.Fatalf("syncer: kube client: %v", err)
	}

	// Ready means "I can reach Git". It stays true while a sync hangs.
	gitAddr := gitAddress(s.repoURL)
	go health.Serve(":8081", func() bool {
		conn, err := net.DialTimeout("tcp", gitAddr, time.Second)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	log.Printf("syncer: applying %s@%s:%s to namespace %s every %s", s.repoURL, s.branch, s.dir, s.namespace, interval)

	var synced plumbing.Hash
	for ctx.Err() == nil {
		head, err := s.remoteHead(ctx)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				log.Printf("syncer: cannot read %s: %v", s.branch, err)
			}
		case head != synced:
			if err := s.sync(ctx, head); err != nil {
				log.Printf("sync %s: failed, will retry: %v", short(head), err)
			} else {
				synced = head
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}
	log.Printf("syncer: shut down cleanly")
}

// remoteHead asks the Git server where the branch is, without fetching.
func (s *syncer) remoteHead(ctx context.Context) (plumbing.Hash, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	remote := git.NewRemote(memory.NewStorage(), &gitconfig.RemoteConfig{Name: "origin", URLs: []string{s.repoURL}})
	refs, err := remote.ListContext(ctx, &git.ListOptions{})
	if err != nil {
		return plumbing.ZeroHash, err
	}
	want := plumbing.NewBranchReferenceName(s.branch)
	for _, ref := range refs {
		if ref.Name() == want {
			return ref.Hash(), nil
		}
	}
	return plumbing.ZeroHash, fmt.Errorf("branch %s not found", s.branch)
}

// sync fetches the branch and applies every manifest under the directory.
func (s *syncer) sync(ctx context.Context, head plumbing.Hash) error {
	fetchCtx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	repo, err := git.CloneContext(fetchCtx, memory.NewStorage(), nil, &git.CloneOptions{
		URL:           s.repoURL,
		ReferenceName: plumbing.NewBranchReferenceName(s.branch),
		SingleBranch:  true,
		Depth:         1,
		Tags:          git.NoTags,
	})
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	ref, err := repo.Head()
	if err != nil {
		return err
	}
	commit, err := repo.CommitObject(ref.Hash())
	if err != nil {
		return err
	}
	if commit.Hash != head {
		// The branch moved between the two calls. Apply what was fetched;
		// the next pass will see the newer head and come back.
		head = commit.Hash
	}
	tree, err := commit.Tree()
	if err != nil {
		return err
	}

	manifests := map[string]string{}
	err = tree.Files().ForEach(func(f *object.File) error {
		ext := path.Ext(f.Name)
		if !strings.HasPrefix(f.Name, s.dir+"/") || (ext != ".yaml" && ext != ".yml") {
			return nil
		}
		content, err := f.Contents()
		if err != nil {
			return err
		}
		manifests[f.Name] = content
		return nil
	})
	if err != nil {
		return err
	}

	names := make([]string, 0, len(manifests))
	for name := range manifests {
		names = append(names, name)
	}
	sort.Strings(names)

	subject, _, _ := strings.Cut(commit.Message, "\n")
	log.Printf("sync %s: started (%q)", short(head), subject)
	for _, name := range names {
		obj, err := s.render(head, name, manifests[name])
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := s.apply(ctx, obj); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		log.Printf("sync %s: applied %s", short(head), name)
	}
	log.Printf("sync %s: done", short(head))
	return nil
}

// render turns a file from the repository into the object to apply.
func (s *syncer) render(head plumbing.Hash, name, content string) (map[string]any, error) {
	var obj map[string]any
	if err := yaml.Unmarshal([]byte(content), &obj); err != nil {
		return nil, err
	}
	if kind, _ := obj["kind"].(string); kind != "ConfigMap" || obj["apiVersion"] != "v1" {
		return nil, fmt.Errorf("only v1 ConfigMaps are synced, found %v %v", obj["apiVersion"], obj["kind"])
	}
	meta, _ := obj["metadata"].(map[string]any)
	if meta == nil || meta["name"] == nil {
		return nil, errors.New("metadata.name is required")
	}

	if annotations, _ := meta["annotations"].(map[string]any); annotations[faultAnnotation] == "hang" {
		log.Printf("sync %s: rendering %s (remote base fetched with no timeout)", short(head), name)
		select {}
	}

	if ns, _ := meta["namespace"].(string); ns == "" {
		meta["namespace"] = s.namespace
	}
	return obj, nil
}

// apply server-side applies one ConfigMap.
func (s *syncer) apply(ctx context.Context, obj map[string]any) error {
	meta := obj["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	namespace, _ := meta["namespace"].(string)

	body, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	force := true
	_, err = s.client.CoreV1().ConfigMaps(namespace).Patch(ctx, name, types.ApplyPatchType, body,
		metav1.PatchOptions{FieldManager: fieldManager, Force: &force})
	return err
}

// gitAddress is the host:port of the Git server, for the readiness check.
func gitAddress(repoURL string) string {
	u, err := url.Parse(repoURL)
	if err != nil || u.Hostname() == "" {
		log.Fatalf("syncer: REPO_URL %q is not a URL", repoURL)
	}
	port := u.Port()
	if port == "" {
		port = "9418"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func short(h plumbing.Hash) string { return h.String()[:7] }

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
