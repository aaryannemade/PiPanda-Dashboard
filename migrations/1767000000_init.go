// Package migrations creates the PiPanda collections and access rules.
package migrations

import (
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/migrations"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

const (
	signedIn = `@request.auth.id != "" && @request.auth.collectionName = "users"`
	isAdmin  = `@request.auth.role = "admin"`
)

func init() {
	migrations.Register(func(app core.App) error {
		for _, step := range []func(core.App) error{settings, users, bambuAccounts, printers, signingCredentials, homeAssistant} {
			if err := step(app); err != nil {
				return err
			}
		}
		return nil
	}, nil)
}

func settings(app core.App) error {
	s := app.Settings()
	s.Meta.AppName = "PiPanda"
	s.Meta.AppURL = "http://pipanda.local"
	// Fewer log rows means fewer SD card writes. 4 is slog's warning level.
	s.Logs.MaxDays = 3
	s.Logs.MinLevel = 4
	s.RateLimits.Enabled = true
	if err := app.Save(s); err != nil {
		return err
	}
	superusers, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		return err
	}
	// There is no mail server to send these with.
	superusers.AuthAlert.Enabled = false
	return app.Save(superusers)
}

func users(app core.App) error {
	c, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	c.Fields.Add(&core.SelectField{Name: "role", Values: []string{"admin", "member"}, MaxSelect: 1, Required: true})
	c.Fields.RemoveByName("avatar")
	c.AuthAlert.Enabled = false
	c.AuthToken.Duration = 30 * 24 * 3600
	// File tokens back the cookie for the camera and thumbnails.
	c.FileToken.Duration = 3600

	self := `id = @request.auth.id`
	otherAdmin := isAdmin + ` && id != @request.auth.id`
	c.ListRule = types.Pointer(self + ` || ` + isAdmin)
	c.ViewRule = c.ListRule
	c.CreateRule = types.Pointer(isAdmin)
	// Nobody can change or delete their own role, so one admin always remains.
	c.UpdateRule = types.Pointer(`(` + self + ` && @request.body.role:isset = false) || (` + otherAdmin + `)`)
	c.DeleteRule = types.Pointer(otherAdmin)
	// Lets an admin reset someone else's password.
	c.ManageRule = types.Pointer(otherAdmin)
	return app.Save(c)
}

func timestamps() []core.Field {
	return []core.Field{
		&core.AutodateField{Name: "created", OnCreate: true},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	}
}

func create(app core.App, c *core.Collection, fields ...core.Field) error {
	c.Fields.Add(append(fields, timestamps()...)...)
	return app.Save(c)
}

func bambuAccounts(app core.App) error {
	c := core.NewBaseCollection("bambu_accounts")
	c.ListRule = types.Pointer(isAdmin)
	c.ViewRule = types.Pointer(isAdmin)
	c.DeleteRule = types.Pointer(isAdmin)
	c.AddIndex("idx_bambu_accounts_account", true, "account, region", "")
	return create(app, c,
		&core.TextField{Name: "label", Max: 100},
		&core.TextField{Name: "account", Required: true, Max: 255},
		&core.SelectField{Name: "region", Values: []string{"global", "china"}, MaxSelect: 1, Required: true},
		&core.TextField{Name: "mqtt_username", Required: true, Hidden: true, Max: 255},
		&core.TextField{Name: "access_token", Required: true, Hidden: true, Max: 20000},
		&core.DateField{Name: "expires_at"},
	)
}

func relation(app core.App, field, collection string) (*core.RelationField, error) {
	target, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		return nil, err
	}
	return &core.RelationField{Name: field, CollectionId: target.Id, MaxSelect: 1, Required: true, CascadeDelete: true}, nil
}

func printers(app core.App) error {
	account, err := relation(app, "bambu_account", "bambu_accounts")
	if err != nil {
		return err
	}
	c := core.NewBaseCollection("printers")
	c.ListRule = types.Pointer(signedIn)
	c.ViewRule = types.Pointer(signedIn)
	c.UpdateRule = types.Pointer(isAdmin + ` && @request.body.serial:isset = false && @request.body.bambu_account:isset = false`)
	c.DeleteRule = types.Pointer(isAdmin)
	c.AddIndex("idx_printers_serial", true, "serial", "")
	return create(app, c,
		account,
		// The serial becomes part of an MQTT topic, so wildcards must not fit.
		&core.TextField{Name: "serial", Required: true, Max: 64, Pattern: `^[A-Za-z0-9_-]+$`},
		&core.TextField{Name: "name", Required: true, Max: 100},
		&core.TextField{Name: "model", Max: 50},
		&core.SelectField{Name: "transport", Values: []string{"cloud", "lan"}, MaxSelect: 1, Required: true},
		&core.TextField{Name: "host", Max: 255, Pattern: `^[A-Za-z0-9.:_\[\]-]*$`},
		&core.TextField{Name: "access_code", Hidden: true, Max: 1000},
		&core.TextField{Name: "camera_stream", Max: 64, Pattern: `^[A-Za-z0-9_-]*$`},
		&core.BoolField{Name: "enabled"},
	)
}

func signingCredentials(app core.App) error {
	account, err := relation(app, "bambu_account", "bambu_accounts")
	if err != nil {
		return err
	}
	c := core.NewBaseCollection("signing_credentials")
	c.AddIndex("idx_signing_credentials_account", true, "bambu_account", "")
	return create(app, c,
		account,
		&core.TextField{Name: "cert", Required: true, Max: 100000},
		&core.TextField{Name: "crl", Required: true, Max: 1000000},
		&core.TextField{Name: "cert_id", Required: true, Max: 1000},
		&core.TextField{Name: "private_key", Required: true, Hidden: true, Max: 20000},
		&core.DateField{Name: "expires_at"},
	)
}

// homeAssistant collections have no API rules, so only the PocketBase dashboard
// can change them. The server checks the connection before a change is saved.
func homeAssistant(app core.App) error {
	if err := create(app, core.NewBaseCollection("home_assistant"),
		&core.URLField{Name: "base_url", Required: true, Presentable: true,
			Help: "Such as http://homeassistant.local:8123. Saving tests the connection."},
		&core.TextField{Name: "token", Required: true, Hidden: true, Max: 20000,
			Help: "A long-lived access token: in Home Assistant, open your profile, then Security. It is stored encrypted. To change it, replace the whole value."},
	); err != nil {
		return err
	}
	entities := core.NewBaseCollection("home_assistant_entities")
	entities.AddIndex("idx_home_assistant_entities_entity", true, "entity_id", "")
	return create(app, entities,
		&core.TextField{Name: "entity_id", Required: true, Presentable: true, Max: 255, Pattern: `^[a-z0-9_]+\.[a-z0-9_]+$`,
			Help: "Such as light.desk_lamp or switch.desk_lamp."},
		&core.SelectField{Name: "group", Values: []string{"light", "temperature", "fan"}, MaxSelect: 1, Required: true,
			Help: "Which card of the dashboard shows it. Temperatures are read-only."},
		&core.NumberField{Name: "position", OnlyInt: true, Help: "Lower numbers come first."},
	)
}
