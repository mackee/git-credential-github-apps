package githubapps

import (
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// expiryMargin keeps a token from expiring in the middle of a git operation.
const expiryMargin = 5 * time.Minute

type tokenInfo struct {
	Token  string
	Expire time.Time
	// Key identifies what the token was issued for.
	Key string
}

// Store is store for token and expires.
type Store interface {
	Save(token string, expire time.Time) error
	Token() string
	Expired() bool
}

type fileStore struct {
	tokenInfo tokenInfo
	path      string
	key       string
}

// NewFileStore returns Store from path of credential file.
//
// The store does not know what its token was issued for. Use
// NewFileStoreWithKey unless the path is used for a single installation.
func NewFileStore(path string) (Store, error) {
	return NewFileStoreWithKey(path, "")
}

// NewFileStoreWithKey returns Store from path of credential file.
// A token that was saved with another key is ignored.
func NewFileStoreWithKey(path, key string) (Store, error) {
	return newFileStore(path, key)
}

func newFileStore(path, key string) (*fileStore, error) {
	fs := &fileStore{path: path, key: key}
	c, err := os.Open(path)
	if os.IsNotExist(err) {
		return fs, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fail to open credential store: %w", err)
	}
	defer c.Close()

	// A broken cache is the same as no cache: the token is fetched again.
	var ti tokenInfo
	if err := gob.NewDecoder(c).Decode(&ti); err == nil && ti.Key == key {
		fs.tokenInfo = ti
	}
	return fs, nil
}

func (f *fileStore) Save(token string, expire time.Time) error {
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("fail to create credential directory: %w", err)
	}
	// Rename a complete file into place, because other git processes may read
	// the cache at the same time. CreateTemp makes it readable only by the user.
	c, err := os.CreateTemp(dir, filepath.Base(f.path)+".tmp*")
	if err != nil {
		return fmt.Errorf("fail to create credential file: %w", err)
	}
	defer os.Remove(c.Name())

	ti := tokenInfo{Token: token, Expire: expire, Key: f.key}
	if err := gob.NewEncoder(c).Encode(ti); err != nil {
		c.Close()
		return fmt.Errorf("fail to encode credential: %w", err)
	}
	if err := c.Close(); err != nil {
		return fmt.Errorf("fail to write credential file: %w", err)
	}
	if err := os.Rename(c.Name(), f.path); err != nil {
		return fmt.Errorf("fail to replace credential file: %w", err)
	}
	f.tokenInfo = ti
	return nil
}

// erase removes the cache if it holds the token.
func (f *fileStore) erase(token string) error {
	if token == "" || f.tokenInfo.Token != token {
		return nil
	}
	if err := os.Remove(f.path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("fail to remove credential file: %w", err)
	}
	f.tokenInfo = tokenInfo{}
	return nil
}

func (f *fileStore) Token() string { return f.tokenInfo.Token }
func (f *fileStore) Expired() bool {
	return f.tokenInfo.Expire.Before(time.Now().Add(expiryMargin))
}
