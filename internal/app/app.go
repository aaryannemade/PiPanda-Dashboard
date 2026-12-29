// Package app assembles PocketBase and the PiPanda services.
package app

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/cloud"
	"git.hellish.dev/adg/pipanda-dashboard/internal/manager"
	"git.hellish.dev/adg/pipanda-dashboard/internal/secret"
	"git.hellish.dev/adg/pipanda-dashboard/internal/server"
	"git.hellish.dev/adg/pipanda-dashboard/internal/store"
	_ "git.hellish.dev/adg/pipanda-dashboard/migrations"
	"git.hellish.dev/adg/pipanda-dashboard/web"
)

type Config struct {
	// StateDir holds the secret key and, in pb_data, the database. Keeping them
	// apart means PocketBase's backups do not contain the key.
	StateDir string
	// Camera is go2rtc's address.
	Camera *url.URL
	// Endpoints replaces Bambu's servers in tests.
	Endpoints func(cloud.Region) cloud.Endpoints
}

type App struct {
	*pocketbase.PocketBase
	Data    *store.Store
	Manager *manager.Manager
}

func New(config Config) *App {
	if config.Endpoints == nil {
		config.Endpoints = cloud.ForRegion
	}
	a := &App{PocketBase: pocketbase.NewWithConfig(pocketbase.Config{
		DefaultDataDir:  filepath.Join(config.StateDir, "pb_data"),
		HideStartBanner: true,
	})}
	a.OnBootstrap().BindFunc(func(e *core.BootstrapEvent) error {
		if a.Data != nil {
			return e.Next()
		}
		if err := os.MkdirAll(config.StateDir, 0o700); err != nil {
			return err
		}
		box, err := secret.Load(filepath.Join(config.StateDir, "secret.key"))
		if err != nil {
			return fmt.Errorf("could not load the secret key: %w", err)
		}
		a.Data = store.New(a, box)
		a.Manager = manager.New(a.Data, config.Endpoints)
		services := server.New(a.Data, a.Manager)
		a.OnServe().BindFunc(func(e *core.ServeEvent) error {
			// `pipanda setup` creates the first account. PocketBase's installer
			// would offer that to whoever opens the site first.
			e.InstallerFunc = nil
			services.Bind(e.Router, web.FS(), config.Camera)
			a.supervise()
			return e.Next()
		})
		return e.Next()
	})
	return a
}

// supervise runs the printer sessions until the app stops.
func (a *App) supervise() {
	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Go(func() { a.Manager.Run(ctx) })
	a.OnTerminate().BindFunc(func(e *core.TerminateEvent) error {
		cancel()
		running.Wait()
		return e.Next()
	})
}

// Serve runs the web server until the app stops.
func (a *App) Serve(address string) error {
	return apis.Serve(a, apis.ServeConfig{HttpAddr: address})
}

// Setup creates the first admin, or resets the password of an existing one. The
// same sign-in also opens the PocketBase dashboard.
func (a *App) Setup(email, password string) error {
	if err := a.RunAllMigrations(); err != nil {
		return err
	}
	return a.RunInTransaction(func(tx core.App) error {
		for _, name := range []string{"users", core.CollectionNameSuperusers} {
			collection, err := tx.FindCollectionByNameOrId(name)
			if err != nil {
				return err
			}
			user, err := tx.FindAuthRecordByEmail(collection, email)
			if err != nil {
				user = core.NewRecord(collection)
				user.SetEmail(email)
			}
			user.SetPassword(password)
			if name == "users" {
				user.Set("role", "admin")
			}
			if err := tx.Save(user); err != nil {
				return err
			}
		}
		return nil
	})
}
