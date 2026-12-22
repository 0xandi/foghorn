package cli

import (
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/pack"
	"github.com/0xandi/foghorn/kit/store"
)

func (a *App) importCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "import [file or built-in pack]",
		Short: "Add the searches and sources of a pack",
		Long: `Import adds the searches of a pack, and the sources it brings to the config
file. A search or source whose name exists already is left as it is, so a
second import changes nothing. Nothing is sent, and no stored item changes
its level. Without an argument it lists the built-in packs.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return a.listPacks()
			}
			return a.importPack(args[0])
		},
	}
}

func (a *App) listPacks() error {
	names, err := pack.Names(a.Packs)
	if err != nil {
		return err
	}
	for _, name := range names {
		data, err := fs.ReadFile(a.Packs, name+".yaml")
		if err != nil {
			return err
		}
		p, err := pack.Parse(data, a.flavour())
		if err != nil {
			return fmt.Errorf("pack %s: %w", name, err)
		}
		fmt.Fprintf(a.Out, "%s: %s (%s, %s)\n", name, p.Name, Count(len(p.Searches), "search", "searches"), Count(len(p.Sources), "source", "sources"))
	}
	if len(names) == 0 {
		fmt.Fprintln(a.Out, "There are no built-in packs.")
	}
	return nil
}

func (a *App) importPack(arg string) error {
	data, err := pack.Read(a.Packs, arg, os.ReadFile)
	if err != nil {
		return err
	}
	p, err := pack.Parse(data, a.flavour())
	if err != nil {
		return fmt.Errorf("pack %s: %w", arg, err)
	}
	c, st, err := a.OpenStore()
	if err != nil {
		return err
	}
	defer st.Close()

	// Check the names before anything is written.
	infos, err := a.describe(c.Path)
	if err != nil {
		return err
	}
	named := func(name string) []string { // keys of the sources with this name
		var keys []string
		for _, in := range infos {
			if strings.EqualFold(in.Name, name) {
				keys = append(keys, in.Key)
			}
		}
		return keys
	}
	var add []core.Source
	var skipped []string
	for _, s := range p.Sources {
		if name := config.SourceName(s); len(named(name)) > 0 {
			skipped = append(skipped, "source "+name)
		} else {
			add = append(add, s)
		}
	}
	have, err := st.Searches()
	if err != nil {
		return err
	}
	var searches []core.Search
	for _, sr := range p.Searches {
		if slices.ContainsFunc(have, func(h core.Search) bool { return strings.EqualFold(h.Name, sr.Name) }) {
			skipped = append(skipped, "search "+sr.Name)
			continue
		}
		for _, name := range sr.Sources {
			n := len(named(name))
			if n == 0 && slices.ContainsFunc(add, func(s core.Source) bool { return strings.EqualFold(config.SourceName(s), name) }) {
				n = 1
			}
			if n != 1 {
				return fmt.Errorf("search %q: %s sources are named %q; nothing was imported", sr.Name, map[bool]string{true: "no", false: "several"}[n == 0], name)
			}
		}
		searches = append(searches, sr)
	}

	if len(add) > 0 {
		if err := config.AddSources(c.Path, add, a.flavour().Kinds); err != nil {
			return err
		}
		for _, s := range add {
			fmt.Fprintf(a.Out, "Added source %s.\n", config.SourceName(s))
		}
		if infos, err = a.describe(c.Path); err != nil {
			return err
		}
	}
	var found []string
	now := time.Now()
	err = st.Tx(func(tx *store.Store) error {
		for _, sr := range searches {
			var keys []string
			for _, name := range sr.Sources {
				k := named(name)
				if len(k) != 1 {
					return fmt.Errorf("search %q: source %q is not polled", sr.Name, name)
				}
				keys = append(keys, k[0])
			}
			sr.Sources = keys
			if err := tx.SaveSearch(&sr, now); err != nil {
				return err
			}
			n, err := engine.Rematch(tx, a.flavour(), sr.ID, now)
			if err != nil {
				return err
			}
			found = append(found, fmt.Sprintf("Added search %s: it finds %s.", sr.Name, Count(n, "stored "+a.flavour().ItemWord(), "stored "+a.flavour().ItemsWord())))
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, line := range found {
		fmt.Fprintln(a.Out, line)
	}
	for _, s := range skipped {
		fmt.Fprintf(a.Out, "Left %s as it is: the name exists already.\n", s)
	}
	return nil
}

// describe lists the sources polled now, also when an entry of the watch
// list had to be left out.
func (a *App) describe(path string) ([]core.SourceInfo, error) {
	plan, _, err := a.Watch(path)
	if err != nil {
		return nil, err
	}
	return engine.Describe(plan.Pollers, nil), nil
}
