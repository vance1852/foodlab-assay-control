package app

import (
	"context"
	"errors"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
	"github.com/vance1852/foodlab-assay-control/internal/domain/retention"
	"github.com/vance1852/foodlab-assay-control/internal/logging"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/security"
	"github.com/vance1852/foodlab-assay-control/internal/service/authsvc"
)

// DefaultLaboratoryCode is the code of the seeded testing site.
const DefaultLaboratoryCode = "SHFA01"

// SeededAccount describes one provisioned account.
type SeededAccount struct {
	Username    string
	DisplayName string
	Role        identity.Role
}

// SeededAccounts are the accounts the bootstrap provisions. The platform needs at
// least these three roles to run a complete inspection: intake, measurement and
// quality review are performed by different people.
var SeededAccounts = []SeededAccount{
	{Username: "intake.officer", DisplayName: "Wu Jiaying", Role: identity.RoleIntakeOfficer},
	{Username: "lab.analyst", DisplayName: "Lin Zhaohui", Role: identity.RoleLabAnalyst},
	{Username: "quality.reviewer", DisplayName: "Zhao Mengqi", Role: identity.RoleQualityReviewer},
}

// Bootstrap seeds the reference data of a fresh database. It is idempotent: an
// existing laboratory short circuits the whole routine, so restarting the process
// never duplicates accounts, slots, methods or instruments.
func Bootstrap(
	ctx context.Context,
	store repository.Store,
	auth *authsvc.Service,
	clk clock.Clock,
	logger *logging.Logger,
) error {
	return BootstrapWithPassword(ctx, store, auth, clk, logger, "")
}

// BootstrapWithPassword seeds reference data using the supplied password. An empty
// password makes the routine generate one and log it once.
func BootstrapWithPassword(
	ctx context.Context,
	store repository.Store,
	auth *authsvc.Service,
	clk clock.Clock,
	logger *logging.Logger,
	password string,
) error {
	if _, err := store.Identity().LaboratoryByCode(ctx, DefaultLaboratoryCode); err == nil {
		logger.Info(ctx, "reference data already present", map[string]string{
			"laboratory": DefaultLaboratoryCode,
		})
		return nil
	} else if !errors.Is(err, apperr.ErrNotFound) {
		return err
	}

	now := clk.Now()
	laboratory, err := store.Identity().CreateLaboratory(ctx, identity.Laboratory{
		Code:         DefaultLaboratoryCode,
		Name:         "Shanghai Food Assay Center",
		AccreditedTo: "CMA 2026-FS-118",
		Active:       true,
		CreatedAt:    now,
	})
	if err != nil {
		return err
	}

	generated := false
	if password == "" {
		password = security.NewReferenceCode("Seed-") + "-1a"
		generated = true
	}
	for _, account := range SeededAccounts {
		if _, err := auth.CreateAccount(ctx, authsvc.AccountInput{
			LaboratoryID: laboratory.ID,
			Username:     account.Username,
			DisplayName:  account.DisplayName,
			Role:         account.Role,
			Password:     password,
		}); err != nil {
			return err
		}
	}
	if generated {
		// Logged once so an operator can sign in and rotate it; nothing is stored
		// in the repository or in the image.
		logger.Warn(ctx, "generated bootstrap password for seeded accounts", map[string]string{
			"laboratory": laboratory.Code,
			"password":   password,
		})
	}

	slots := []retention.Slot{
		{Code: "FRZ-01", Zone: "frozen", TemperatureC: -18, Capacity: 4},
		{Code: "CHL-01", Zone: "chilled", TemperatureC: 4, Capacity: 6},
		{Code: "CHL-02", Zone: "chilled", TemperatureC: 6, Capacity: 6},
		{Code: "AMB-01", Zone: "ambient", TemperatureC: 20, Capacity: 8},
	}
	for _, slot := range slots {
		slot.LaboratoryID = laboratory.ID
		slot.Status = retention.SlotAvailable
		slot.Version = 1
		slot.UpdatedAt = now
		if _, err := store.Retention().CreateSlot(ctx, slot); err != nil {
			return err
		}
	}

	methods := []analysis.Method{
		{
			Code: "GB5009-268-DAIRY-PB", Name: "Lead in dairy products", Matrix: "dairy",
			Analyte: "lead", LimitValue: 0.05, Unit: "mg/kg", TurnaroundHours: 48,
		},
		{
			Code: "GB4789-2-DAIRY-APC", Name: "Aerobic plate count in dairy products", Matrix: "dairy",
			Analyte: "aerobic plate count", LimitValue: 50000, Unit: "CFU/g", TurnaroundHours: 72,
		},
		{
			Code: "GB5009-33-FROZEN-NO2", Name: "Nitrite in frozen food", Matrix: "frozen_food",
			Analyte: "nitrite", LimitValue: 30, Unit: "mg/kg", TurnaroundHours: 48,
		},
		{
			Code: "GB5009-22-GRAIN-AFB1", Name: "Aflatoxin B1 in grain", Matrix: "grain",
			Analyte: "aflatoxin B1", LimitValue: 5, Unit: "ug/kg", TurnaroundHours: 60,
		},
		{
			Code: "GB23200-113-VEG-PEST", Name: "Pesticide residues in vegetables", Matrix: "vegetable",
			Analyte: "chlorpyrifos", LimitValue: 0.1, Unit: "mg/kg", TurnaroundHours: 36,
		},
		{
			Code: "GB5009-17-AQUATIC-HG", Name: "Methylmercury in aquatic products", Matrix: "aquatic_product",
			Analyte: "methylmercury", LimitValue: 0.5, Unit: "mg/kg", TurnaroundHours: 48,
		},
	}
	for _, method := range methods {
		method.Active = true
		method.CreatedAt = now
		if _, err := store.Analysis().CreateMethod(ctx, method); err != nil {
			return err
		}
	}

	instruments := []analysis.Instrument{
		{Code: "ICP-01", Model: "ICP-MS 7900", CalibrationDueAt: now.Add(90 * 24 * time.Hour)},
		{Code: "GC-01", Model: "GC-MS 8890", CalibrationDueAt: now.Add(60 * 24 * time.Hour)},
		{Code: "LC-01", Model: "HPLC 1260", CalibrationDueAt: now.Add(45 * 24 * time.Hour)},
		{Code: "INC-01", Model: "Microbiology incubator MIR-254", CalibrationDueAt: now.Add(30 * 24 * time.Hour)},
	}
	for _, instrument := range instruments {
		instrument.LaboratoryID = laboratory.ID
		instrument.Status = analysis.InstrumentIdle
		instrument.Version = 1
		instrument.UpdatedAt = now
		if _, err := store.Analysis().CreateInstrument(ctx, instrument); err != nil {
			return err
		}
	}

	logger.Info(ctx, "reference data seeded", map[string]string{
		"laboratory":  laboratory.Code,
		"accounts":    itoa(len(SeededAccounts)),
		"slots":       itoa(len(slots)),
		"methods":     itoa(len(methods)),
		"instruments": itoa(len(instruments)),
	})
	return nil
}
