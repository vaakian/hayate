package engine

import (
	"context"
	"time"

	"github.com/vaakian/hayate/internal/search"
)

// Providers are the search sources the settings name.
func Providers(st Settings) []search.Provider {
	var out []search.Provider
	for _, ix := range st.Indexers {
		if ix.URL != "" {
			out = append(out, search.Torznab{Label: ix.Name, URL: ix.URL, APIKey: ix.APIKey})
		}
	}
	if st.Archive {
		out = append(out, search.Archive{})
	}
	return out
}

// Search asks the settings' sources for query, on the trackers' route.
func (e *Engine) Search(ctx context.Context, query string) search.Outcome {
	return search.Search(ctx, e.HTTPClient(20*time.Second), Providers(e.Settings()), query, 25*time.Second)
}
