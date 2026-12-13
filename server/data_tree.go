package main

import (
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
)

type dataTreeNode struct {
	Name     string
	IsDir    bool
	Children []*dataTreeNode
}

var dataTreeTemplate = template.Must(template.New("data-tree").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Simitify data files</title>
<style>
  :root { color-scheme: dark; font-family: system-ui, sans-serif; background: #101512; color: #edf5ee; }
  body { max-width: 70rem; margin: auto; padding: 1.5rem; }
  h1 { font-size: 1.6rem; }
  p { color: #a5b6aa; }
  ul { list-style: none; margin: .2rem 0; padding-left: 1.25rem; border-left: 1px solid #344b3b; }
  li { margin: .35rem 0; overflow-wrap: anywhere; }
  summary { cursor: pointer; color: #b8f476; }
  .file { color: #edf5ee; }
  .empty { color: #a5b6aa; font-style: italic; }
</style>
</head>
<body>
<h1>Simitify data files</h1>
<p>Files currently stored in the server data directory.</p>
{{if .Children}}
<ul>{{template "nodes" .Children}}</ul>
{{else}}<p class="empty">The data directory is empty.</p>{{end}}
</body>
</html>
{{define "nodes"}}{{range .}}
<li>{{if .IsDir}}<details><summary>{{.Name}}/</summary>{{if .Children}}<ul>{{template "nodes" .Children}}</ul>{{else}}<p class="empty">Empty folder</p>{{end}}</details>{{else}}<span class="file">{{.Name}}</span>{{end}}</li>
{{end}}{{end}}`))

func readDataTree(root string) (*dataTreeNode, error) {
	tree := &dataTreeNode{Name: filepath.Base(root), IsDir: true}
	var walk func(string, *dataTreeNode) error
	walk = func(dir string, node *dataTreeNode) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("reading %s: %w", dir, err)
		}
		for _, entry := range entries {
			child := &dataTreeNode{Name: entry.Name(), IsDir: entry.IsDir()}
			node.Children = append(node.Children, child)
			// A symlink is shown as an entry without following its target.
			if entry.Type()&fs.ModeSymlink == 0 && child.IsDir {
				if err := walk(filepath.Join(dir, entry.Name()), child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(root, tree); err != nil {
		return nil, err
	}
	return tree, nil
}

func (s *store) dataTree(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/data" && r.URL.Path != "/data/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tree, err := readDataTree(s.root)
	if err != nil {
		http.Error(w, "could not read data directory", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return
	}
	if err := dataTreeTemplate.Execute(w, tree); err != nil {
		return
	}
}
