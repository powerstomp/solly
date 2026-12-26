package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/powerstomp/solly/internal/transfers"
)

type listSearchesOutput struct {
	Body struct {
		Items []SearchSessionDTO `json:"items"`
	}
}

type searchIDInput struct {
	ID string `path:"id" minLength:"1"`
}

type startSearchInput struct {
	Body StartSearchRequest
}

type searchSessionOutput struct {
	Body SearchSessionDTO
}

// SearchFilterParams defines shared query filters for flat and grouped search results.
type SearchFilterParams struct {
	Sort          SearchSort `query:"sort" enum:",rank,arrival,none,size,bitrate,quality,duration,filename,dir,ext,username,user,country,speed,queue" default:"rank" doc:"Sort field. Defaults to rank; use arrival or none for raw arrival order. username is an alias for user; quality sorts by audio quality (lossless/bit depth/bitrate)."`
	Ext           string     `query:"ext" doc:"Comma-separated allowed file extensions (e.g. flac,mp3)."`
	RequireExt    string     `query:"require_ext" doc:"Comma-separated extensions that a folder must contain."`
	Rank          string     `query:"rank" doc:"Optional override for the ranking spec (defaults to config search_rank_spec)."`
	RankCutoff    int        `query:"rank_cutoff" minimum:"0" doc:"Optional override for preferred-match cutoff rules."`
	Query         string     `query:"q" doc:"Case-insensitive substring filter applied within results."`
	MinBitrate    uint32     `query:"min_bitrate"`
	MinSize       uint64     `query:"min_size"`
	MaxSize       uint64     `query:"max_size"`
	SlotAvailable string     `query:"slot_available" enum:",true,false"`
	PublicOnly    string     `query:"public_only" enum:",true,false"`
}

func (p SearchFilterParams) toQuery(offset, limit int, dir SortDir) SearchResultsQuery {
	sortField := p.Sort
	switch sortField {
	case "":
		sortField = SearchSortRank
	case SearchSortArrival, SearchSortNone:
		sortField = ""
	case SearchSortRank, SearchSortSize, SearchSortBitrate, SearchSortQuality,
		SearchSortDuration, SearchSortFilename, SearchSortDir, SearchSortExt,
		SearchSortUsername, SearchSortUser, SearchSortCountry, SearchSortSpeed, SearchSortQueue:
	}
	var slotPtr *bool
	switch p.SlotAvailable {
	case "true":
		v := true
		slotPtr = &v
	case "false":
		v := false
		slotPtr = &v
	}
	var publicPtr *bool
	switch p.PublicOnly {
	case "true":
		v := true
		publicPtr = &v
	case "false":
		v := false
		publicPtr = &v
	}
	return SearchResultsQuery{
		Offset:        offset,
		Limit:         limit,
		Sort:          string(sortField),
		Dir:           string(dir),
		Ext:           p.Ext,
		RequireExt:    p.RequireExt,
		Rank:          p.Rank,
		RankCutoff:    p.RankCutoff,
		Query:         p.Query,
		MinBitrate:    p.MinBitrate,
		MinSize:       p.MinSize,
		MaxSize:       p.MaxSize,
		SlotAvailable: slotPtr,
		PublicOnly:    publicPtr,
	}
}

type searchResultsInput struct {
	ID     string  `path:"id" minLength:"1"`
	Offset int     `query:"offset" minimum:"0" default:"0"`
	Limit  int     `query:"limit" minimum:"1" maximum:"500" default:"100"`
	Dir    SortDir `query:"dir" enum:",asc,desc" default:"desc"`
	SearchFilterParams
}

type searchResultsOutput struct {
	Body SearchResultsPage
}

type searchGroupedResultsInput struct {
	ID     string  `path:"id" minLength:"1"`
	Offset int     `query:"offset" minimum:"0" default:"0"`
	Limit  int     `query:"limit" minimum:"1" maximum:"200" default:"30"`
	Dir    SortDir `query:"dir" enum:",asc,desc" default:"desc"`
	SearchFilterParams
}

type searchGroupedResultsOutput struct {
	Body SearchGroupedResultsPage
}

type listWishlistsOutput struct {
	Body struct {
		Items       []WishlistDTO `json:"items"`
		IntervalSec int           `json:"interval_sec"`
		NextRunAt   time.Time     `json:"next_run_at,omitzero"`
	}
}

type createWishlistInput struct {
	Body CreateWishlistRequest
}

type wishlistOutput struct {
	Body WishlistDTO
}

type wishlistIDInput struct {
	ID string `path:"id" minLength:"1"`
}

type deleteWishlistInput struct {
	ID            string `path:"id" minLength:"1"`
	DemoteSession bool   `query:"demote_session"`
}

type deleteWishlistOutput struct {
	Body struct {
		Status         string            `json:"status"`
		DemotedSession *SearchSessionDTO `json:"demoted_session,omitempty"`
	}
}

type listHistoryInput struct {
	Limit int `query:"limit" minimum:"1" maximum:"500" default:"100"`
}

type listHistoryOutput struct {
	Body struct {
		Items []SearchHistoryDTO `json:"items"`
	}
}

type deleteHistoryInput struct {
	Query string `query:"q"`
}

type browseInput struct {
	Username string `path:"username" minLength:"1"`
	Dir      string `query:"dir"`
	Refresh  bool   `query:"refresh"`
}

type browseOutput struct {
	Body BrowseTreeDTO
}

type browseChildrenOutput struct {
	Body BrowseChildrenDTO
}

type browseRefreshInput struct {
	Username string `path:"username" minLength:"1"`
}

type listCachedBrowsesOutput struct {
	Body struct {
		Items []CachedBrowseDTO `json:"items"`
	}
}

type browseFolderInput struct {
	Username string `path:"username" minLength:"1"`
	Dir      string `query:"dir" minLength:"1"`
}

type browseFolderOutput struct {
	Body BrowseFolderDTO
}

type browseSearchInput struct {
	Username string `path:"username" minLength:"1"`
	Query    string `query:"q" minLength:"1"`
	Limit    int    `query:"limit" minimum:"1" maximum:"500" default:"100"`
}

type browseSearchOutput struct {
	Body BrowseSearchDTO
}

type downloadFolderInput struct {
	Username string `path:"username" minLength:"1"`
	Body     DownloadFolderRequest
}

type downloadFolderOutput struct {
	Body struct {
		Items []transfers.TransferDTO `json:"items"`
	}
}

func registerSearchRoutes(api huma.API, deps Dependencies) {
	huma.Register(api, huma.Operation{
		OperationID: "list-searches",
		Method:      http.MethodGet,
		Path:        "/api/v1/searches",
		Summary:     "List active outbound search sessions",
		Tags:        []string{"Search"},
	}, func(ctx context.Context, _ *struct{}) (*listSearchesOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		items := deps.Search.ListSearches(ctx)
		out := &listSearchesOutput{}
		out.Body.Items = items
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "start-search",
		Method:        http.MethodPost,
		Path:          "/api/v1/searches",
		Summary:       "Start a new outbound Soulseek search",
		Description:   "Dispatches the search immediately and returns 503 if not connected to the Soulseek server. Soulseek has no end-of-search packet; poll GET /api/v1/searches/{id} (or listen for search.updated SSE events) until idle is true (15s after the last hit) or your deadline expires.",
		DefaultStatus: http.StatusCreated,
		Errors:        []int{http.StatusBadRequest, http.StatusServiceUnavailable},
		Tags:          []string{"Search"},
	}, func(ctx context.Context, in *startSearchInput) (*searchSessionOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		sess, err := deps.Search.StartSearch(ctx, in.Body)
		if err != nil {
			return nil, mapErr(err)
		}
		return &searchSessionOutput{Body: sess}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-search",
		Method:      http.MethodGet,
		Path:        "/api/v1/searches/{id}",
		Summary:     "Get an outbound search session by ID",
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable},
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *searchIDInput) (*searchSessionOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		sess, err := deps.Search.GetSearch(ctx, in.ID)
		if err != nil {
			return nil, mapErr(err)
		}
		return &searchSessionOutput{Body: sess}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "stop-search",
		Method:      http.MethodDelete,
		Path:        "/api/v1/searches/{id}",
		Summary:     "Stop and delete an outbound search session",
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable},
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *searchIDInput) (*statusMessageOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		if err := deps.Search.StopSearch(ctx, in.ID); err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-search-results",
		Method:      http.MethodGet,
		Path:        "/api/v1/searches/{id}/results",
		Summary:     "Get paginated, sorted, and filtered search results",
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable},
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *searchResultsInput) (*searchResultsOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		page, err := deps.Search.Results(ctx, in.ID, in.toQuery(in.Offset, in.Limit, in.Dir))
		if err != nil {
			return nil, mapErr(err)
		}
		return &searchResultsOutput{Body: page}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-search-grouped-results",
		Method:      http.MethodGet,
		Path:        "/api/v1/searches/{id}/groups",
		Summary:     "Get paginated search results grouped by user and folder",
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable},
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *searchGroupedResultsInput) (*searchGroupedResultsOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		page, err := deps.Search.GroupedResults(ctx, in.ID, in.toQuery(in.Offset, in.Limit, in.Dir))
		if err != nil {
			return nil, mapErr(err)
		}
		return &searchGroupedResultsOutput{Body: page}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-wishlists",
		Method:      http.MethodGet,
		Path:        "/api/v1/wishlists",
		Summary:     "List saved wishlist queries",
		Tags:        []string{"Search"},
	}, func(ctx context.Context, _ *struct{}) (*listWishlistsOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		items, err := deps.Search.ListWishlists(ctx)
		if err != nil {
			return nil, mapErr(err)
		}
		out := &listWishlistsOutput{}
		out.Body.Items = items
		if sp, ok := deps.Search.(WishlistScheduleProvider); ok {
			out.Body.IntervalSec, out.Body.NextRunAt = sp.WishlistSchedule(ctx)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "upsert-wishlist",
		Method:        http.MethodPost,
		Path:          "/api/v1/wishlists",
		Summary:       "Create or update a wishlist query",
		DefaultStatus: http.StatusCreated,
		Errors:        []int{http.StatusBadRequest, http.StatusConflict, http.StatusServiceUnavailable},
		Tags:          []string{"Search"},
	}, func(ctx context.Context, in *createWishlistInput) (*wishlistOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		w, err := deps.Search.UpsertWishlist(ctx, in.Body)
		if err != nil {
			return nil, mapErr(err)
		}
		return &wishlistOutput{Body: w}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-wishlist",
		Method:      http.MethodDelete,
		Path:        "/api/v1/wishlists/{id}",
		Summary:     "Delete a wishlist query",
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable},
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *deleteWishlistInput) (*deleteWishlistOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		demoted, err := deps.Search.DeleteWishlist(ctx, in.ID, in.DemoteSession)
		if err != nil {
			return nil, mapErr(err)
		}
		var out deleteWishlistOutput
		out.Body.Status = "ok"
		out.Body.DemotedSession = demoted
		return &out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "open-wishlist-search",
		Method:      http.MethodPost,
		Path:        "/api/v1/wishlists/{id}/search",
		Summary:     "Open or trigger a search session for a saved wishlist",
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable},
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *wishlistIDInput) (*searchSessionOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		sess, err := deps.Search.OpenWishlistSearch(ctx, in.ID)
		if err != nil {
			return nil, mapErr(err)
		}
		return &searchSessionOutput{Body: sess}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-search-history",
		Method:      http.MethodGet,
		Path:        "/api/v1/search-history",
		Summary:     "List recent outbound search queries",
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *listHistoryInput) (*listHistoryOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		items, err := deps.Search.ListHistory(ctx, in.Limit)
		if err != nil {
			return nil, mapErr(err)
		}
		out := &listHistoryOutput{}
		out.Body.Items = items
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-search-history",
		Method:      http.MethodDelete,
		Path:        "/api/v1/search-history",
		Summary:     "Delete a single search history query or clear all history",
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *deleteHistoryInput) (*statusMessageOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		var err error
		if in.Query != "" {
			err = deps.Search.DeleteHistory(ctx, in.Query)
		} else {
			err = deps.Search.ClearHistory(ctx)
		}
		if err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})
}

func registerBrowseRoutes(api huma.API, deps Dependencies) {
	huma.Register(api, huma.Operation{
		OperationID: "list-cached-browses",
		Method:      http.MethodGet,
		Path:        "/api/v1/browse",
		Summary:     "List cached remote user browse sessions currently in memory",
		Tags:        []string{"Browse"},
	}, func(ctx context.Context, _ *struct{}) (*listCachedBrowsesOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		items := deps.Browse.ListCached(ctx)
		out := &listCachedBrowsesOutput{}
		out.Body.Items = items
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "close-browse-user",
		Method:      http.MethodDelete,
		Path:        "/api/v1/browse/{username}",
		Summary:     "Evict a cached remote user browse tree from memory",
		Tags:        []string{"Browse"},
	}, func(ctx context.Context, in *browseRefreshInput) (*statusMessageOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		deps.Browse.CloseCached(ctx, in.Username)
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "browse-user",
		Method:      http.MethodGet,
		Path:        "/api/v1/browse/{username}",
		Summary:     "Fetch or inspect a remote user's shared folder tree",
		Errors:      []int{http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusServiceUnavailable, http.StatusGatewayTimeout},
		Tags:        []string{"Browse"},
	}, func(ctx context.Context, in *browseInput) (*browseOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		tree, err := deps.Browse.GetTree(ctx, in.Username, in.Dir, in.Refresh)
		if err != nil {
			return nil, mapErr(err)
		}
		return &browseOutput{Body: tree}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "browse-user-folder",
		Method:      http.MethodGet,
		Path:        "/api/v1/browse/{username}/folder",
		Summary:     "Fetch contents of a single remote folder without fetching the user's full share list",
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable, http.StatusGatewayTimeout},
		Tags:        []string{"Browse"},
	}, func(ctx context.Context, in *browseFolderInput) (*browseFolderOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		folder, err := deps.Browse.GetFolder(ctx, in.Username, in.Dir)
		if err != nil {
			return nil, mapErr(err)
		}
		return &browseFolderOutput{Body: folder}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "search-browse-user",
		Method:      http.MethodGet,
		Path:        "/api/v1/browse/{username}/search",
		Summary:     "Search files inside a remote user's cached browse tree",
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable},
		Tags:        []string{"Browse"},
	}, func(ctx context.Context, in *browseSearchInput) (*browseSearchOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		res, err := deps.Browse.SearchTree(ctx, in.Username, in.Query, in.Limit)
		if err != nil {
			return nil, mapErr(err)
		}
		return &browseSearchOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "browse-user-children",
		Method:      http.MethodGet,
		Path:        "/api/v1/browse/{username}/children",
		Summary:     "List immediate child folders and files under a remote user's path",
		Errors:      []int{http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusServiceUnavailable, http.StatusGatewayTimeout},
		Tags:        []string{"Browse"},
	}, func(ctx context.Context, in *browseInput) (*browseChildrenOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		children, err := deps.Browse.GetChildren(ctx, in.Username, in.Dir, in.Refresh)
		if err != nil {
			return nil, mapErr(err)
		}
		return &browseChildrenOutput{Body: children}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "refresh-browse-user",
		Method:      http.MethodPost,
		Path:        "/api/v1/browse/{username}/refresh",
		Summary:     "Request a fresh share list from a remote user",
		Tags:        []string{"Browse"},
	}, func(ctx context.Context, in *browseRefreshInput) (*statusMessageOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		if err := deps.Browse.RefreshTree(ctx, in.Username); err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "download-browse-folder",
		Method:        http.MethodPost,
		Path:          "/api/v1/browse/{username}/download-folder",
		Summary:       "Enqueue all or selected files in a remote user's folder for download",
		Description:   "Supports batch downloading a subset via files and/or exts, optional recursive subfolder traversal, and relative dest_subdir staging within download_dir. Uses the cached browse tree when available or fetches the single folder directly when recursive is false.",
		DefaultStatus: http.StatusCreated,
		Errors:        []int{http.StatusBadRequest, http.StatusNotFound, http.StatusServiceUnavailable, http.StatusGatewayTimeout},
		Tags:          []string{"Browse"},
	}, func(ctx context.Context, in *downloadFolderInput) (*downloadFolderOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		items, err := deps.Browse.DownloadFolder(ctx, in.Username, in.Body)
		if err != nil {
			return nil, mapErr(err)
		}
		out := &downloadFolderOutput{}
		out.Body.Items = items
		return out, nil
	})
}
