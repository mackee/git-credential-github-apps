package githubapps

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v88/github"
)

// Auther provides API Token with authentication on GitHub Apps.
type Auther interface {
	FetchToken(context.Context) (string, error)
}

type auther struct {
	atr            *ghinstallation.AppsTransport
	installationID int64
	login          string
	baseURL        string
	store          Store
}

// NewAutherFromFile is constructor with filename that private key for Auther.
func NewAutherFromFile(privateKey string, appID int64, options ...AutherOption) (Auther, error) {
	tr := http.DefaultTransport
	atr, err := ghinstallation.NewAppsTransportKeyFromFile(tr, appID, privateKey)
	if err != nil {
		return nil, fmt.Errorf("cannot create apps transport: %w", err)
	}

	a := &auther{atr: atr}
	for _, o := range options {
		err := o(a)
		if err != nil {
			return nil, fmt.Errorf("fail to initialize by option: %w", err)
		}
	}

	return a, nil
}

func (a *auther) FetchToken(ctx context.Context) (string, error) {
	if a.store != nil && !a.store.Expired() {
		return a.store.Token(), nil
	}

	t, err := a.fetchToken(ctx)
	if err != nil {
		return "", err
	}

	if a.store != nil {
		err := a.store.Save(t.GetToken(), t.GetExpiresAt().Time)
		if err != nil {
			return "", err
		}
	}

	return t.GetToken(), nil
}

func (a *auther) fetchToken(ctx context.Context) (*github.InstallationToken, error) {
	client, err := a.newClient()
	if err != nil {
		return nil, fmt.Errorf("fail to create GitHub client: %w", err)
	}

	id := a.installationID
	if id == 0 {
		id, err = findInstallation(ctx, client, a.login)
		if err != nil {
			return nil, err
		}
	}
	token, _, err := client.Apps.CreateInstallationToken(ctx, id, nil)
	if err != nil {
		return nil, fmt.Errorf("fail to create installation token: %w", err)
	}
	return token, nil
}

func (a *auther) newClient() (*github.Client, error) {
	options := []github.ClientOptionsFunc{github.WithTransport(a.atr)}
	if a.baseURL != "" {
		options = append(options, github.WithEnterpriseURLs(a.baseURL, a.baseURL))
	}
	return github.NewClient(options...)
}

func findInstallation(ctx context.Context, client *github.Client, login string) (int64, error) {
	lo := &github.ListOptions{PerPage: 100}
	for {
		ins, resp, err := client.Apps.ListInstallations(ctx, lo)
		if err != nil {
			return 0, fmt.Errorf("fail to fetch installations: %w", err)
		}
		for _, in := range ins {
			if strings.EqualFold(login, in.GetAccount().GetLogin()) {
				return in.GetID(), nil
			}
		}
		if resp.NextPage == 0 {
			return 0, fmt.Errorf("%s is not found in installations", login)
		}
		lo.Page = resp.NextPage
	}
}

// AutherOption is set parameter. This is like a Functional Option Pattern.
type AutherOption func(*auther) error

// WithLogin is optional parameter for Auther.
// This provides to search a installation ID from login name.
// The search runs only when a new token is needed, with the context of FetchToken.
func WithLogin(_ context.Context, login string) AutherOption {
	return func(a *auther) error {
		a.login = login
		return nil
	}
}

// WithInstallationID is option parameter with installation ID for Auther.
func WithInstallationID(id int64) AutherOption {
	return func(a *auther) error {
		a.installationID = id
		return nil
	}
}

// WithBaseURL provides change api endpoint. For GitHub Enterprise
// The scheme defaults to https, and "/api/v3" is added if the URL needs it.
func WithBaseURL(base string) AutherOption {
	return func(a *auther) error {
		if !strings.Contains(base, "://") {
			base = "https://" + base
		}
		a.baseURL = base
		return nil
	}
}

// WithStore provides injection token store to Auther.
func WithStore(store Store) AutherOption {
	return func(a *auther) error {
		a.store = store
		return nil
	}
}
