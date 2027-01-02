package ui

import (
	"strings"
	"testing"

	jstore "github.com/josuebrunel/jokod/internal/infra/store"

	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestModelPickerSearchAndProviderFilter(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	p, err := newModelPicker(store, "", "high")
	if err != nil {
		t.Fatalf("newModelPicker: %v", err)
	}
	if len(p.items) == 0 || len(p.items) != len(p.all) {
		t.Fatalf("expected all models, got %d items / %d all", len(p.items), len(p.all))
	}
	if p.variant != "high" {
		t.Errorf("variant = %q, want high", p.variant)
	}
	p.appendText("deepseek")
	if len(p.items) == 0 {
		t.Fatal("expected matches for deepseek")
	}
	for _, c := range p.items {
		if !strings.Contains(strings.ToLower(c.Model+" "+c.Provider), "deepseek") {
			t.Errorf("unexpected match for deepseek: %+v", c)
		}
	}
	p.appendText(" pro")
	if len(p.items) != 1 || p.items[0].Model != "deepseek-v4-pro" {
		t.Errorf("multi-term search = %+v, want deepseek-v4-pro", p.items)
	}
	p.backspace()
	p.clearQuery()
	if len(p.items) != len(p.all) {
		t.Errorf("clear query did not restore all models: %d != %d", len(p.items), len(p.all))
	}

	google, err := newModelPicker(store, "google", "")
	if err != nil {
		t.Fatalf("newModelPicker google: %v", err)
	}
	for _, c := range google.all {
		if c.Provider != "google" {
			t.Errorf("provider filter leaked %q", c.Provider)
		}
	}
	google.appendText("neon")
	if len(google.items) != 1 || google.items[0].Model != "gemini-4-neon" {
		t.Errorf("google neon filter = %+v", google.items)
	}
	google.appendText("zzz")
	if len(google.items) != 0 {
		t.Errorf("expected no matches, got %+v", google.items)
	}
}

func TestModelPickerFavoritesPersist(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	p, err := newModelPicker(store, "", "")
	if err != nil {
		t.Fatalf("newModelPicker: %v", err)
	}
	first, ok := p.current()
	if !ok {
		t.Fatal("nothing selected")
	}
	p.toggleFavorite(store)
	favs := store.FavoriteModels()
	if len(favs) != 1 || favs[0].Provider != first.Provider || favs[0].Model != first.Model {
		t.Fatalf("favorites after toggle = %+v", favs)
	}
	if len(p.items) == 0 || p.items[0].Provider != first.Provider || p.items[0].Model != first.Model || !p.items[0].Favorite {
		t.Errorf("favorite should be pinned first: %+v", p.items[0])
	}

	p.move(1)
	second, _ := p.current()
	p.toggleFavorite(store)
	if len(store.FavoriteModels()) != 2 {
		t.Errorf("expected 2 favorites, got %+v", store.FavoriteModels())
	}

	reopened, err := newModelPicker(store, "", "")
	if err != nil {
		t.Fatalf("newModelPicker reopened: %v", err)
	}
	if !reopened.items[0].Favorite || !reopened.items[1].Favorite {
		t.Errorf("favorites not loaded from config: %+v", reopened.items[:2])
	}
	if reopened.items[0].Model != first.Model || reopened.items[1].Model != second.Model {
		t.Errorf("favorites order wrong: %+v", reopened.items[:2])
	}
	cfg := testutil.ReadConfigJSON(t, store.ConfigPath())
	if len(cfg.Favorites) != 2 {
		t.Errorf("config favorites = %+v", cfg.Favorites)
	}

	reopened.toggleFavorite(store)
	if len(store.FavoriteModels()) != 1 {
		t.Errorf("expected unfavorite to remove one, got %+v", store.FavoriteModels())
	}
	cfg = testutil.ReadConfigJSON(t, store.ConfigPath())
	if len(cfg.Favorites) != 1 {
		t.Errorf("config favorites after unfavorite = %+v", cfg.Favorites)
	}
}

func TestApplyModelChoiceUpdatesAgentAndConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &app.Agent{Store: store}
	choice := modelChoice{
		Provider:      "google",
		ProviderLabel: "Google",
		Model:         "gemini-4-neon",
	}
	if err := applyModelChoice(store, agent, choice, "high"); err != nil {
		t.Fatalf("applyModelChoice: %v", err)
	}
	if agent.Provider != "google" || agent.Model != "gemini-4-neon" || agent.Effort != "high" {
		t.Errorf("agent state = provider %q model %q effort %q", agent.Provider, agent.Model, agent.Effort)
	}
	if !strings.HasPrefix(agent.BaseURL, "https://generativelanguage.googleapis.com") {
		t.Errorf("agent baseURL = %q", agent.BaseURL)
	}
	cfg := testutil.ReadConfigJSON(t, store.ConfigPath())
	if cfg.Provider != "google" || cfg.Model != "gemini-4-neon" || cfg.Variant != "high" {
		t.Errorf("saved config = provider %q model %q variant %q", cfg.Provider, cfg.Model, cfg.Variant)
	}

	t.Setenv("GEMINI_API_KEY", "gemini-test")
	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.Provider.Name != "google" || rc.Model != "gemini-4-neon" || rc.Variant != "high" || rc.APIKey != "gemini-test" {
		t.Errorf("resolved = %+v", rc)
	}
}

func TestPickerViewRendersSectionsAndHints(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	p, err := newModelPicker(store, "", "high")
	if err != nil {
		t.Fatalf("newModelPicker: %v", err)
	}
	p.toggleFavorite(store)
	m := &model{store: store, picker: p, width: 120, height: 35}
	view := m.pickerView()
	for _, want := range []string{"Search models", "Favorites", "Models", "esc", "ctrl+f", "ctrl+v variant:"} {
		if !strings.Contains(view, want) {
			t.Errorf("picker view missing %q\n%s", want, view)
		}
	}
}

func TestModelPickerSearchUsesCatalogDisplayNames(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	p, err := newModelPicker(store, "", "")
	if err != nil {
		t.Fatalf("newModelPicker: %v", err)
	}
	p.appendText("1214")
	found := map[string]bool{}
	for _, c := range p.items {
		found[c.Provider+"/"+c.Model] = true
		if c.Provider == "deepseek" && c.Model == "deepseek-flash" && c.Name != "DeepSeek V4.1 Flash 1214" {
			t.Errorf("deepseek display name = %q", c.Name)
		}
	}
	for _, want := range []string{
		"deepseek/deepseek-flash",
		"opencode/deepseek-v4.1-flash-free",
		"opencode/deepseek-v4.1-flash",
		"opencode/deepseek-v4.1-flash-fast",
		"opencode/deepseek-v4.1-flash-ultra-fast",
		"openrouter/deepseek/deepseek-v4.1-flash-1214",
	} {
		if !found[want] {
			t.Errorf("search 1214 missing %s (got %v)", want, found)
		}
	}

	p.clearQuery()
	p.appendText("V4.1 Flash 1214 Free")
	if len(p.items) != 1 || p.items[0].Model != "deepseek-v4.1-flash-free" {
		t.Errorf("name search = %+v, want deepseek-v4.1-flash-free", p.items)
	}
	m := &model{store: store, picker: p, width: 120, height: 35}
	if view := m.pickerView(); !strings.Contains(view, "DeepSeek V4.1 Flash 1214 Free") {
		t.Errorf("picker view should show display name:\n%s", view)
	}
}
