package engine

// setGitea changes the engine's Gitea settings.
func setGitea(e *Engine, change func(*Forge)) {
	settings, _ := e.Forge("gitea")
	change(&settings)
	e.SetForge("gitea", settings)
}
