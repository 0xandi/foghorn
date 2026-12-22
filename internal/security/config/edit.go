package config

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/kit/config"
)

// Init writes Template to path. It refuses to overwrite an existing file.
func Init(path string) error {
	return config.Init(path, strings.ReplaceAll(Template, `"foghorn `, `"`+security.App.Command+" "))
}

// AddWatch appends ids to the watch list in the file at path, skipping ids
// already present. Comments and formatting elsewhere are kept.
func AddWatch(path string, ids ...string) error {
	return config.Edit(path, func(root *yaml.Node) error {
		watch, err := config.List(root, "watch")
		if err != nil {
			return err
		}
		for _, id := range ids {
			if config.Index(watch, id) < 0 {
				config.Append(watch, config.String(id))
			}
		}
		return nil
	})
}

// RemoveWatch removes id from the watch list. It returns an error if id is
// not watched. Own technology definitions are kept.
func RemoveWatch(path string, id string) error {
	return config.Edit(path, func(root *yaml.Node) error {
		watch, err := config.List(root, "watch")
		if err != nil {
			return err
		}
		i := config.Index(watch, id)
		if i < 0 {
			return fmt.Errorf("%s is not watched: give the id exactly as \"%s watch list\" shows it", id, security.App.Command)
		}
		config.Remove(watch, i)
		return nil
	})
}

// AddTechnology validates t (exec allowed), appends it to `technologies`
// and adds its id to the watch list. Errors if the id is already defined
// in the file.
func AddTechnology(path string, t security.Technology) error {
	return putTechnology(path, t, false)
}

// SaveTechnology is AddTechnology that replaces an existing definition with
// the same id, keeping the comments around it. A registry entry with that id
// is overridden from then on.
func SaveTechnology(path string, t security.Technology) error {
	return putTechnology(path, t, true)
}

func putTechnology(path string, t security.Technology, replace bool) error {
	if err := t.Validate(true); err != nil {
		return err
	}
	return config.Edit(path, func(root *yaml.Node) error {
		techs, err := config.List(root, "technologies")
		if err != nil {
			return err
		}
		var n yaml.Node
		if err := n.Encode(t); err != nil {
			return err
		}
		switch i := indexOfTechnology(techs, t.ID); {
		case i >= 0 && !replace:
			return fmt.Errorf("technology %s is already defined in %s", t.ID, path)
		case i >= 0:
			old := techs.Content[i]
			n.HeadComment, n.LineComment, n.FootComment = old.HeadComment, old.LineComment, old.FootComment
			techs.Content[i] = &n
		default:
			techs.Style = 0 // a [] list would otherwise put the whole entry on one line
			config.Append(techs, &n)
		}

		watch, err := config.List(root, "watch")
		if err != nil {
			return err
		}
		if config.Index(watch, t.ID) < 0 {
			config.Append(watch, config.String(t.ID))
		}
		return nil
	})
}

// RemoveTechnology deletes your own definition of id from `technologies`.
// The watch list is not changed, so a registry entry with the same id
// applies again.
func RemoveTechnology(path, id string) error {
	return config.Edit(path, func(root *yaml.Node) error {
		techs, err := config.List(root, "technologies")
		if err != nil {
			return err
		}
		i := indexOfTechnology(techs, id)
		if i < 0 {
			return fmt.Errorf("%s does not define %s", path, id)
		}
		config.Remove(techs, i)
		return nil
	})
}

// indexOfTechnology returns the position of the entry with id in techs, or -1.
func indexOfTechnology(techs *yaml.Node, id string) int {
	return slices.IndexFunc(techs.Content, func(n *yaml.Node) bool {
		v := config.Value(n, "id")
		return v != nil && v.Value == id
	})
}
