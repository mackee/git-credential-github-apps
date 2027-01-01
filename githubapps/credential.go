package githubapps

import (
	"context"
	"crypto/sha256"
	"errors"
	goflag "flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	defaultAPIBaseURL    = "api.github.com"
	defaultCacheFilename = "git-credential-github-apps-token-cache"
)

var (
	ErrShowHelp = errors.New("receive show help args")
)

// Runner provides retrieving token
type Runner struct {
	hostname   string
	privateKey string
	appID      int64
	args       []string
	options    []AutherOption
	store      *fileStore
}

// Hostname returns hostname from arguments
func (r *Runner) Hostname() string {
	return r.hostname
}

// Args returns command options not contains parsed.
func (r *Runner) Args() []string {
	return r.args
}

// Run returns credentials
func (r *Runner) Run(ctx context.Context) (string, error) {
	return readCredential(ctx, r.privateKey, r.appID, r.options)
}

// Erase removes the token from the cache, because git reports that the server
// rejected it. It does nothing if the cache holds another token.
func (r *Runner) Erase(token string) error {
	if r.store == nil {
		return nil
	}
	return r.store.erase(token)
}

// ParseArgs is retrieve github apps credentials with command line options.
func ParseArgs() (*Runner, error) {
	return parseArgs(goflag.CommandLine, os.Args[1:])
}

func parseArgs(flag *goflag.FlagSet, args []string) (*Runner, error) {
	var (
		privateKey     string
		appID          int64
		installationID int64
		login          string
		hostname       string
		apibase        string
		cachefile      string
		showHelp       bool
	)
	flag.StringVar(&privateKey, "privatekey", "private_key.pem", "private key of GitHub Apps")
	flag.Int64Var(&appID, "appid", 0, "App ID of GitHub Apps")
	flag.Int64Var(&installationID, "installationid", 0, "Installation ID of organization or user on GitHub Apps")
	flag.StringVar(&login, "login", "", "login name of organization or user. if not set -installationid, search from Installation ID by use value.")
	flag.StringVar(&hostname, "hostname", "github.com", "hostname as using for an accessing in git")
	flag.StringVar(&apibase, "apibase", "api.github.com", "API hostname as using for a fetching GitHub APIs")
	flag.StringVar(
		&cachefile, "cachefile", "",
		"filename as save cached token (default: a file for each app and installation in the user cache directory)",
	)
	flag.BoolVar(&showHelp, "h", false, "show this help")

	if err := flag.Parse(args); err != nil {
		return nil, err
	}

	if showHelp {
		flag.PrintDefaults()
		return nil, ErrShowHelp
	}

	if privateKey == "" || appID == 0 {
		return nil, fmt.Errorf("must be set -privatekey and -appid")
	}
	if installationID == 0 && login == "" {
		return nil, fmt.Errorf("must be set -installationid or -login")
	}

	options := []AutherOption{WithInstallationID(installationID)}
	target := strconv.FormatInt(installationID, 10)
	if installationID == 0 {
		options = append(options, WithLogin(context.Background(), login))
		target = "login:" + strings.ToLower(login)
	}
	if defaultAPIBaseURL != apibase {
		options = append(options, WithBaseURL(apibase))
	}

	// -cachefile "" disables the cache.
	var store *fileStore
	cacheSet := false
	flag.Visit(func(f *goflag.Flag) { cacheSet = cacheSet || f.Name == "cachefile" })
	if !cacheSet || cachefile != "" {
		key := fmt.Sprintf("%s %d %s", apibase, appID, target)
		if !cacheSet {
			cachedir, err := os.UserCacheDir()
			if err != nil {
				return nil, fmt.Errorf("fail to detect cache dir: %w", err)
			}
			sum := sha256.Sum256([]byte(key))
			cachefile = filepath.Join(cachedir, fmt.Sprintf("%s-%x", defaultCacheFilename, sum[:8]))
		}
		var err error
		store, err = newFileStore(cachefile, key)
		if err != nil {
			return nil, err
		}
		options = append(options, WithStore(store))
	}

	return &Runner{
		hostname:   hostname,
		options:    options,
		privateKey: privateKey,
		appID:      appID,
		args:       flag.Args(),
		store:      store,
	}, nil
}

func readCredential(ctx context.Context, privateKey string, appID int64, options []AutherOption) (string, error) {
	auther, err := NewAutherFromFile(privateKey, appID, options...)
	if err != nil {
		return "", err
	}

	return auther.FetchToken(ctx)
}
