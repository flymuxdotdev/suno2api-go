package main

import (
	"context"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/data"
)

// migrate applies pending migrations without starting the server, for
// deployments that run schema changes as their own step.
func migrate(c *conf.Data) error {
	db, err := data.OpenDB(c.GetDatabase())
	if err != nil {
		return err
	}
	defer db.Close()
	return data.Migrate(context.Background(), db)
}
