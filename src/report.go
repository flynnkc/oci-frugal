package main

import (
	"time"

	"github.com/flynnkc/oci-frugal/src/pkg/controller"
)

type report struct {
	Shutdown   string              `json:"shutdown"`
	DryRun     bool                `json:"dry_run"`
	Phase      string              `json:"phase"`
	ExitCode   int                 `json:"exit_code"`
	StartedAt  time.Time           `json:"started_at"`
	FinishedAt time.Time           `json:"finished_at"`
	Regions    []controller.Result `json:"regions"`
	Summary    runSummary          `json:"summary"`
	Error      string              `json:"error,omitempty"`
}

type errorResponse struct {
	ExitCode int    `json:"exit_code"`
	Error    string `json:"error"`
}

type runSummary struct {
	Regions              int           `json:"regions"`
	FailedRegions        int           `json:"failed_regions"`
	SearchItems          int           `json:"search_items"`
	Resources            outcomeCounts `json:"resources"`
	Operations           outcomeCounts `json:"operations"`
	UncertainSubmissions int           `json:"uncertain_submissions"`
}

type outcomeCounts struct {
	Total     int `json:"total"`
	Skipped   int `json:"skipped"`
	Planned   int `json:"planned"`
	Noop      int `json:"noop"`
	Submitted int `json:"submitted"`
	Failed    int `json:"failed"`
}

func (counts *outcomeCounts) add(status string) {
	counts.Total++
	switch status {
	case "skipped":
		counts.Skipped++
	case "planned":
		counts.Planned++
	case "noop":
		counts.Noop++
	case "submitted":
		counts.Submitted++
	case "failed":
		counts.Failed++
	}
}

func summarize(regions []controller.Result) runSummary {
	summary := runSummary{Regions: len(regions)}
	for _, region := range regions {
		if region.Error != "" {
			summary.FailedRegions++
		}
		summary.SearchItems += region.SearchItems
		for _, resource := range region.Resources {
			summary.Resources.add(resource.Status)
			for _, op := range resource.Operations {
				summary.Operations.add(op.Status)
				if op.Submission == "uncertain" {
					summary.UncertainSubmissions++
				}
			}
		}
	}
	return summary
}
