package cli

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Sakuralaaa/Atoll/internal/api"
	"github.com/Sakuralaaa/Atoll/internal/client"
)

var (
	volNameRe  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	volOwnerRe = regexp.MustCompile(`^[0-9]+(:[0-9]+)?$`)
	volCleanRe = regexp.MustCompile(`[^a-z0-9-]+`)
)

// ParseVolume parses [NAME:]/PATH[:ro]. Without NAME the name is the last element of PATH
// (lowercased, other characters replaced by "-"), e.g. /var/lib/data -> data.
func ParseVolume(s string) (api.Volume, error) {
	in := strings.TrimSpace(s)
	v := api.Volume{}
	rest := in
	if strings.HasSuffix(rest, ":ro") {
		v.ReadOnly, rest = true, strings.TrimSuffix(rest, ":ro")
	} else if strings.HasSuffix(rest, ":rw") {
		rest = strings.TrimSuffix(rest, ":rw")
	}
	if !strings.HasPrefix(rest, "/") {
		i := strings.Index(rest, ":")
		if i <= 0 {
			return v, fmt.Errorf("volume %q: give [NAME:]/PATH[:ro], e.g. data:/data", in)
		}
		v.Name, rest = rest[:i], rest[i+1:]
	}
	v.MountPath = rest
	if !path.IsAbs(v.MountPath) || path.Clean(v.MountPath) == "/" {
		return v, fmt.Errorf("volume %q: the mount path must be an absolute path other than /", in)
	}
	v.MountPath = path.Clean(v.MountPath)
	if v.Name == "" {
		v.Name = strings.Trim(volCleanRe.ReplaceAllString(strings.ToLower(path.Base(v.MountPath)), "-"), "-")
		if len(v.Name) > 63 {
			v.Name = strings.Trim(v.Name[:63], "-")
		}
	}
	if !volNameRe.MatchString(v.Name) {
		return v, fmt.Errorf("volume %q: name %q must be a lowercase DNS label (a-z, 0-9, -)", in, v.Name)
	}
	return v, nil
}

// mergeVolumes adds vols to cur, replacing a volume of the same name (an adopted host path
// stays as it is; the server refuses to move its mount path). changed reports whether
// anything differs from cur.
func mergeVolumes(cur, vols []api.Volume) (out []api.Volume, changed bool, err error) {
	out = append([]api.Volume{}, cur...)
	for _, v := range vols {
		idx := -1
		for i := range out {
			if out[i].Name == v.Name {
				idx = i
			} else if path.Clean(out[i].MountPath) == v.MountPath {
				return nil, false, fmt.Errorf("volume %s is already mounted at %s; remove it first or use the name %s", out[i].Name, v.MountPath, out[i].Name)
			}
		}
		if idx < 0 {
			out = append(out, v)
			changed = true
			continue
		}
		o := out[idx]
		n := o
		n.MountPath, n.ReadOnly = v.MountPath, v.ReadOnly
		if v.Owner != "" {
			n.Owner = v.Owner
		}
		if n != o {
			out[idx], changed = n, true
		}
	}
	return out, changed, nil
}

// AddVolumes adds or replaces volumes of a service and redeploys it when something changed.
func AddVolumes(ctx context.Context, c *client.Client, s *api.Service, vols []api.Volume) (*api.Service, bool, error) {
	next, changed, err := mergeVolumes(s.Volumes, vols)
	if err != nil || !changed {
		return s, false, err
	}
	out, err := c.UpdateService(ctx, s.ID, map[string]any{"volumes": next})
	return out, err == nil, err
}

// RemoveVolumes unmounts volumes by name and redeploys. The data stays on the server until
// the service is deleted; adding a volume of the same name mounts it again.
func RemoveVolumes(ctx context.Context, c *client.Client, s *api.Service, names []string) (*api.Service, error) {
	drop := map[string]bool{}
	for _, n := range names {
		drop[n] = true
	}
	next := []api.Volume{}
	for _, v := range s.Volumes {
		if drop[v.Name] {
			delete(drop, v.Name)
			continue
		}
		next = append(next, v)
	}
	for n := range drop {
		return nil, fmt.Errorf("service %s has no volume %q", s.Name, n)
	}
	return c.UpdateService(ctx, s.ID, map[string]any{"volumes": next})
}

func volumeOpts(v api.Volume) string {
	var o []string
	if v.ReadOnly {
		o = append(o, "ro")
	}
	if v.Owner != "" {
		o = append(o, "owner="+v.Owner)
	}
	if v.HostPath != "" {
		o = append(o, "host="+v.HostPath)
	}
	if len(o) == 0 {
		return "-"
	}
	return strings.Join(o, ",")
}

func newVolumesCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "volumes", Aliases: []string{"volume", "vol"}, Short: "List, add and remove a service's volumes"}
	var service, project string
	svcFlags := func(c *cobra.Command) {
		c.Flags().StringVarP(&service, "service", "s", "", "service name or id")
		c.Flags().StringVarP(&project, "project", "p", "", "project name or id (to disambiguate service names)")
	}
	resolve := func(cmd *cobra.Command) (*client.Client, *api.Service, error) {
		if service == "" {
			return nil, nil, fmt.Errorf("-s SERVICE is required")
		}
		c, err := app.client()
		if err != nil {
			return nil, nil, err
		}
		s, err := c.ResolveService(ctxOf(cmd), project, service)
		return c, s, err
	}
	ls := &cobra.Command{
		Use: "ls -s SERVICE", Aliases: []string{"list"}, Short: "List a service's volumes", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, s, err := resolve(cmd)
			if err != nil {
				return err
			}
			vols := s.Volumes
			if vols == nil {
				vols = []api.Volume{}
			}
			if app.JSON {
				return app.printJSON(vols)
			}
			tw := app.table()
			fmt.Fprintln(tw, "NAME\tMOUNT\tOPTIONS")
			for _, v := range vols {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", v.Name, v.MountPath, volumeOpts(v))
			}
			return tw.Flush()
		},
	}
	svcFlags(ls)
	var ro bool
	var owner string
	add := &cobra.Command{
		Use: "add [NAME:]/PATH... -s SERVICE [--ro] [--owner UID[:GID]]", Aliases: []string{"set"},
		Short: "Mount volumes in a service (a volume of the same name is changed); redeploys",
		Long: "Adds persistent volumes (stored on the service's server under /var/lib/atoll/volumes) and\n" +
			"redeploys the service. Without NAME the name is the last element of PATH. A volume that\n" +
			"already exists with that name is moved to the new path / options (its data is kept).\n" +
			"--owner hands the still-empty volume directory to that user, for images that do not run as root.\n" +
			"Needs the deploy permission.",
		Example: "  atoll volumes add data:/data -s api\n  atoll volumes add /var/lib/app /etc/app:ro -s api --owner 1000:1000",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if owner != "" && !volOwnerRe.MatchString(owner) {
				return fmt.Errorf("--owner must be UID or UID:GID")
			}
			var vols []api.Volume
			for _, a := range args {
				v, err := ParseVolume(a)
				if err != nil {
					return err
				}
				v.ReadOnly = v.ReadOnly || ro
				v.Owner = owner
				vols = append(vols, v)
			}
			c, s, err := resolve(cmd)
			if err != nil {
				return err
			}
			out, changed, err := AddVolumes(ctxOf(cmd), c, s, vols)
			if err != nil {
				return err
			}
			if app.JSON {
				return app.printJSON(out.Volumes)
			}
			if !changed {
				fmt.Fprintf(app.Out, "%s: volumes unchanged\n", s.Name)
				return nil
			}
			fmt.Fprintf(app.Out, "%s: volumes updated, redeploying\n", out.Name)
			return nil
		},
	}
	svcFlags(add)
	add.Flags().BoolVar(&ro, "ro", false, "mount read-only")
	add.Flags().StringVar(&owner, "owner", "", "UID or UID:GID that owns the new (empty) volume directory")
	rm := &cobra.Command{
		Use: "rm NAME... -s SERVICE", Aliases: []string{"remove", "delete"},
		Short: "Unmount volumes from a service; redeploys. The data stays on the server until the service is deleted",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, s, err := resolve(cmd)
			if err != nil {
				return err
			}
			out, err := RemoveVolumes(ctxOf(cmd), c, s, args)
			if err != nil {
				return err
			}
			if app.JSON {
				return app.printJSON(out.Volumes)
			}
			fmt.Fprintf(app.Out, "%s: removed %s, redeploying (data kept on the server)\n", out.Name, strings.Join(args, ", "))
			return nil
		},
	}
	svcFlags(rm)
	cmd.AddCommand(ls, add, rm)
	return cmd
}
