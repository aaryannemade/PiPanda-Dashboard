package migrations

import (
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/migrations"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

// A sign-in provider may create users. The server chooses their role, and
// other sign-ups stay closed.
func init() {
	setCreateRule := func(rule *string) func(core.App) error {
		return func(app core.App) error {
			c, err := app.FindCollectionByNameOrId("users")
			if err != nil {
				return err
			}
			c.CreateRule = rule
			return app.Save(c)
		}
	}
	migrations.Register(setCreateRule(types.Pointer(`@request.context = "oauth2"`)), setCreateRule(nil))
}
