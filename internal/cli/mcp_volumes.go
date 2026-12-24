package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/Sakuralaaa/Atoll/internal/api"
	"github.com/Sakuralaaa/Atoll/internal/client"
)

// volumeMCPTools are volume_list, volume_add and volume_remove (same as `atoll volumes`).
func volumeMCPTools(t func(mcp.Tool, mcpBody) server.ServerTool) []server.ServerTool {
	return []server.ServerTool{
		t(tool("volume_list", "List a service's persistent volumes: name, mount_path, read_only, owner (host_path only for adopted Docker bind mounts).", true, false, svcArgs()...),
			func(ctx context.Context, c *client.Client, r mcp.CallToolRequest) (any, error) {
				s, err := resolveSvc(ctx, c, r)
				if err != nil {
					return nil, err
				}
				if s.Volumes == nil {
					return []api.Volume{}, nil
				}
				return s.Volumes, nil
			}),
		t(tool("volume_add", "Mount a persistent volume in a service (stored on its server) and redeploy it. A volume that already exists with that name is moved to the new mount_path/options and keeps its data. Same as `atoll volumes add`.", false, false,
			append(svcArgs(),
				mcp.WithString("mount_path", mcp.Required(), mcp.Description("absolute path in the container, e.g. /data")),
				mcp.WithString("name", mcp.Description("volume name, a lowercase DNS label (default: last element of mount_path)")),
				mcp.WithBoolean("read_only", mcp.Description("mount read-only")),
				mcp.WithString("owner", mcp.Description("UID or UID:GID that owns the new (empty) volume directory, for images that do not run as root")))...),
			func(ctx context.Context, c *client.Client, r mcp.CallToolRequest) (any, error) {
				mp, err := reqStr(r, "mount_path")
				if err != nil {
					return nil, err
				}
				spec := mp
				if n := strings.TrimSpace(r.GetString("name", "")); n != "" {
					spec = n + ":" + mp
				}
				v, err := ParseVolume(spec)
				if err != nil {
					return nil, err
				}
				v.ReadOnly = r.GetBool("read_only", false)
				if o := strings.TrimSpace(r.GetString("owner", "")); o != "" {
					if !volOwnerRe.MatchString(o) {
						return nil, fmt.Errorf("owner must be UID or UID:GID")
					}
					v.Owner = o
				}
				s, err := resolveSvc(ctx, c, r)
				if err != nil {
					return nil, err
				}
				out, changed, err := AddVolumes(ctx, c, s, []api.Volume{v})
				if err != nil {
					return nil, err
				}
				if !changed {
					return fmt.Sprintf("%s: volume %s already mounted at %s; nothing changed", s.Name, v.Name, v.MountPath), nil
				}
				return map[string]any{"service": out.Name, "volumes": out.Volumes, "redeploying": true}, nil
			}),
		t(tool("volume_remove", "Unmount volumes from a service and redeploy it. The data stays on the server until the service is deleted (volume_add with the same name mounts it again). Same as `atoll volumes rm`.", false, false,
			append(svcArgs(), mcp.WithArray("names", mcp.Required(), mcp.WithStringItems(), mcp.Description("volume names from volume_list")))...),
			func(ctx context.Context, c *client.Client, r mcp.CallToolRequest) (any, error) {
				names := r.GetStringSlice("names", nil)
				if len(names) == 0 {
					return nil, fmt.Errorf("names is required")
				}
				s, err := resolveSvc(ctx, c, r)
				if err != nil {
					return nil, err
				}
				out, err := RemoveVolumes(ctx, c, s, names)
				if err != nil {
					return nil, err
				}
				return map[string]any{"service": out.Name, "volumes": out.Volumes, "redeploying": true}, nil
			}),
	}
}
