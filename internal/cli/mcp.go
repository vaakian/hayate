package cli

import (
	"context"
	"os"

	"github.com/vaakian/hayate/internal/mcp"
)

func cmdMCP(c *ctx, args []string) int {
	if _, err := parse(c.flags(), args); err != nil {
		return c.fail(err)
	}
	home, _ := os.UserHomeDir()
	s := mcp.New(c.cl, c.env.Version, home)
	s.Ready = func(ctx context.Context) error {
		c.env.TTY = false // stdout is the protocol's; say nothing
		return c.ready()
	}
	ctx, stop := c.interrupt()
	defer stop()
	if err := s.Serve(ctx, c.env.Stdin, c.env.Stdout); err != nil {
		return c.fail(err)
	}
	return ExitOK
}
