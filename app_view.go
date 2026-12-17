package axon

import "github.com/yekern/axon/view"

// View returns the view renderer, or nil when no template directory is
// configured/present.
func (a *Application) View() *view.Renderer { return a.view }

// SetView stores the assembled view renderer.
func (a *Application) SetView(v *view.Renderer) error {
	return a.setNonCoreDependency("view", func() { a.view = v })
}
