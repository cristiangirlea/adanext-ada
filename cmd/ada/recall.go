package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/cristiangirlea/adanext-ada/config"
	"github.com/cristiangirlea/adanext-ada/memory"
)

func recallCommand(ctx context.Context, s config.Settings, args []string, in io.Reader, out io.Writer) error {
	k := s.Knowledge
	if k == nil || len(args) == 0 {
		return memory.ErrBriefUnavailable
	}
	r, err := memory.OpenRecall(s.DataDir, memory.BriefScope{User: s.Owner, TenantID: k.TenantID, ProjectID: k.ProjectID, Revision: k.Revision})
	if err != nil {
		return err
	}
	defer r.Close()
	var value any
	switch {
	case args[0] == "mcp" && len(args) == 1:
		return recallMCP(ctx, r, in, out)
	case args[0] == "embed" && len(args) == 1:
		value, err = r.Embed(ctx)
	case args[0] == "hybrid" && len(args) > 1:
		value, err = r.Hybrid(ctx, strings.Join(args[1:], " "))
	case args[0] == "sync" && len(args) == 1:
		return r.Sync(ctx)
	case args[0] == "search" && len(args) > 1:
		value, err = r.Search(ctx, strings.Join(args[1:], " "))
	case args[0] == "digest" && len(args) <= 2:
		value, err = r.Digest(ctx, strings.Join(args[1:], ""))
	case args[0] == "open" && len(args) == 2:
		value, err = r.Open(ctx, args[1])
	default:
		return memory.ErrBriefUnavailable
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(value)
}
