package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/powerstomp/sovlseek/internal/transfers"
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

type searchResultsInput struct {
	ID            string `path:"id" minLength:"1"`
	Offset        int    `query:"offset" minimum:"0" default:"0"`
	Limit         int    `query:"limit" minimum:"1" maximum:"500" default:"100"`
	Sort          string `query:"sort" enum:",size,bitrate,quality,duration,filename,dir,ext,username,user,country,speed,queue" default:""`
	Dir           string `query:"dir" enum:",asc,desc" default:"asc"`
	Ext           string `query:"ext"`
	Query         string `query:"q"`
	MinBitrate    uint32 `query:"min_bitrate"`
	MinSize       uint64 `query:"min_size"`
	MaxSize       uint64 `query:"max_size"`
	SlotAvailable string `query:"slot_available" enum:",true,false"`
}

type searchResultsOutput struct {
	Body SearchResultsPage
}

type searchGroupedResultsInput struct {
	ID            string `path:"id" minLength:"1"`
	Offset        int    `query:"offset" minimum:"0" default:"0"`
	Limit         int    `query:"limit" minimum:"1" maximum:"200" default:"30"`
	Sort          string `query:"sort" enum:",size,bitrate,quality,duration,filename,dir,ext,username,user,country,speed,queue" default:""`
	Dir           string `query:"dir" enum:",asc,desc" default:"desc"`
	Ext           string `query:"ext"`
	Query         string `query:"q"`
	MinBitrate    uint32 `query:"min_bitrate"`
	MinSize       uint64 `query:"min_size"`
	MaxSize       uint64 `query:"max_size"`
	SlotAvailable string `query:"slot_available" enum:",true,false"`
}

type searchGroupedResultsOutput struct {
	Body SearchGroupedResultsPage
}

type listWishlistsOutput struct {
	Body struct {
		Items []WishlistDTO `json:"items"`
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

type listHistoryInput struct {
	Limit int `query:"limit" minimum:"1" maximum:"500" default:"100"`
}

type listHistoryOutput struct {
	Body struct {
		Items []SearchHistoryDTO `json:"items"`
	}
}

type deleteHistoryInput struct {
	Query string `query:"query"`
}

type browseInput struct {
	Username string `path:"username" minLength:"1"`
	Path     string `query:"path"`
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

type downloadFolderInput struct {
	Username string `path:"username" minLength:"1"`
	Body     DownloadFolderRequest
}

type downloadFolderOutput struct {
	Body struct {
		Items []transfers.Snapshot `json:"items"`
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
		if items == nil {
			items = []SearchSessionDTO{}
		}
		out := &listSearchesOutput{}
		out.Body.Items = items
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "start-search",
		Method:        http.MethodPost,
		Path:          "/api/v1/searches",
		Summary:       "Start a new outbound Soulseek search",
		DefaultStatus: http.StatusCreated,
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
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *searchResultsInput) (*searchResultsOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		var slotPtr *bool
		switch in.SlotAvailable {
		case "true":
			v := true
			slotPtr = &v
		case "false":
			v := false
			slotPtr = &v
		}
		page, err := deps.Search.Results(ctx, in.ID, SearchResultsQuery{
			Offset:        in.Offset,
			Limit:         in.Limit,
			Sort:          in.Sort,
			Dir:           in.Dir,
			Ext:           in.Ext,
			Query:         in.Query,
			MinBitrate:    in.MinBitrate,
			MinSize:       in.MinSize,
			MaxSize:       in.MaxSize,
			SlotAvailable: slotPtr,
		})
		if err != nil {
			return nil, mapErr(err)
		}
		if page.Items == nil {
			page.Items = []SearchHitDTO{}
		}
		return &searchResultsOutput{Body: page}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-search-grouped-results",
		Method:      http.MethodGet,
		Path:        "/api/v1/searches/{id}/groups",
		Summary:     "Get paginated search results grouped by user and folder",
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *searchGroupedResultsInput) (*searchGroupedResultsOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		var slotPtr *bool
		switch in.SlotAvailable {
		case "true":
			v := true
			slotPtr = &v
		case "false":
			v := false
			slotPtr = &v
		}
		page, err := deps.Search.GroupedResults(ctx, in.ID, SearchResultsQuery{
			Offset:        in.Offset,
			Limit:         in.Limit,
			Sort:          in.Sort,
			Dir:           in.Dir,
			Ext:           in.Ext,
			Query:         in.Query,
			MinBitrate:    in.MinBitrate,
			MinSize:       in.MinSize,
			MaxSize:       in.MaxSize,
			SlotAvailable: slotPtr,
		})
		if err != nil {
			return nil, mapErr(err)
		}
		if page.Users == nil {
			page.Users = []SearchUserGroupDTO{}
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
		if items == nil {
			items = []WishlistDTO{}
		}
		out := &listWishlistsOutput{}
		out.Body.Items = items
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "upsert-wishlist",
		Method:        http.MethodPost,
		Path:          "/api/v1/wishlists",
		Summary:       "Create or update a wishlist query",
		DefaultStatus: http.StatusCreated,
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
		Tags:        []string{"Search"},
	}, func(ctx context.Context, in *wishlistIDInput) (*statusMessageOutput, error) {
		if deps.Search == nil {
			return nil, mapErr(ErrUnavailable)
		}
		if err := deps.Search.DeleteWishlist(ctx, in.ID); err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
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
		if items == nil {
			items = []SearchHistoryDTO{}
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
		OperationID: "browse-user",
		Method:      http.MethodGet,
		Path:        "/api/v1/browse/{username}",
		Summary:     "Fetch or inspect a remote user's shared folder tree",
		Tags:        []string{"Browse"},
	}, func(ctx context.Context, in *browseInput) (*browseOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		tree, err := deps.Browse.GetTree(ctx, in.Username, in.Path, in.Refresh)
		if err != nil {
			return nil, mapErr(err)
		}
		if tree.Folders == nil {
			tree.Folders = []BrowseFolderDTO{}
		}
		return &browseOutput{Body: tree}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "browse-user-children",
		Method:      http.MethodGet,
		Path:        "/api/v1/browse/{username}/children",
		Summary:     "List immediate child folders and files under a remote user's path",
		Tags:        []string{"Browse"},
	}, func(ctx context.Context, in *browseInput) (*browseChildrenOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		children, err := deps.Browse.GetChildren(ctx, in.Username, in.Path, in.Refresh)
		if err != nil {
			return nil, mapErr(err)
		}
		if children.Subfolders == nil {
			children.Subfolders = []string{}
		}
		if children.Files == nil {
			children.Files = []RemoteFileDTO{}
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
		Summary:       "Enqueue all files in a remote user's folder for download",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Browse"},
	}, func(ctx context.Context, in *downloadFolderInput) (*downloadFolderOutput, error) {
		if deps.Browse == nil {
			return nil, mapErr(ErrUnavailable)
		}
		items, err := deps.Browse.DownloadFolder(ctx, in.Username, in.Body)
		if err != nil {
			return nil, mapErr(err)
		}
		if items == nil {
			items = []transfers.Snapshot{}
		}
		out := &downloadFolderOutput{}
		out.Body.Items = items
		return out, nil
	})
}
