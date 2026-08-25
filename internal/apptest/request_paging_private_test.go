package apptest

import (
	"context"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/app"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
)

// TestPagedRequestListingKeepsEarlierPagesIntact checks that walking the request
// workspace page by page returns independent pages: reading the second page must not
// change what the first page reported, and the two pages must not repeat rows.
func TestPagedRequestListingKeepsEarlierPagesIntact(t *testing.T) {
	h := newHarness(t)
	officer := h.login("intake.officer")

	created := make([]string, 0, 6)
	for i := 0; i < 6; i++ {
		created = append(created, h.createRequest(officer, "CL-PAGING-01", "dairy", "routine").Code)
	}
	if len(created) != 6 {
		t.Fatalf("expected six inspection requests, got %d", len(created))
	}

	account, err := h.store().Identity().UserByUsername(context.Background(), app.DefaultLaboratoryCode, "intake.officer")
	if err != nil {
		t.Fatalf("load intake officer: %v", err)
	}
	ctx := reqctx.WithPrincipal(context.Background(), identity.Principal{User: account})

	query := repository.RequestQuery{
		Sort: repository.Sort{Field: "code", Direction: repository.SortAscending},
		Page: repository.Page{Number: 1, Size: 2},
	}
	firstPage, err := h.app.Intake.ListRequests(ctx, query)
	if err != nil {
		t.Fatalf("read the first page: %v", err)
	}
	if len(firstPage.Items) != 2 || firstPage.Total != 6 {
		t.Fatalf("unexpected first page: %d items of %d total", len(firstPage.Items), firstPage.Total)
	}
	firstCodes := []string{firstPage.Items[0].Code, firstPage.Items[1].Code}

	query.Page.Number = 2
	secondPage, err := h.app.Intake.ListRequests(ctx, query)
	if err != nil {
		t.Fatalf("read the second page: %v", err)
	}
	if len(secondPage.Items) != 2 {
		t.Fatalf("unexpected second page: %d items", len(secondPage.Items))
	}

	if firstPage.Items[0].Code != firstCodes[0] || firstPage.Items[1].Code != firstCodes[1] {
		t.Fatalf("reading page two rewrote page one: %q %q became %q %q",
			firstCodes[0], firstCodes[1], firstPage.Items[0].Code, firstPage.Items[1].Code)
	}
	for _, first := range firstPage.Items {
		for _, second := range secondPage.Items {
			if first.ID == second.ID {
				t.Fatalf("request %s appears on both pages", first.Code)
			}
		}
	}

	query.Page.Number = 3
	thirdPage, err := h.app.Intake.ListRequests(ctx, query)
	if err != nil {
		t.Fatalf("read the third page: %v", err)
	}
	seen := map[int64]bool{}
	for _, page := range []repository.RequestPage{firstPage, secondPage, thirdPage} {
		for _, item := range page.Items {
			if seen[item.ID] {
				t.Fatalf("request %s was reported twice while walking the pages", item.Code)
			}
			seen[item.ID] = true
		}
	}
	if len(seen) != 6 {
		t.Fatalf("walking three pages of two must cover six requests, got %d", len(seen))
	}
}
