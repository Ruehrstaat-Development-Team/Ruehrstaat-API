package migrations

import (
	"fmt"

	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationLogisticsID = "20261208_006_logistics"

// Colonisation projects become logistics operations of the type colonisation. The tables are
// renamed, not copied, so their rows stay. A finished project is an operation in phase done.
var migrationLogistics = Migration{
	ID:       migrationLogisticsID,
	Desc:     "Turn colonisation projects into logistics operations with types and phases",
	Requires: []string{"carriers"},
	Up: func(db *gorm.DB) error {
		for _, r := range logisticsRenames {
			if err := renameLogisticsTable(db, r); err != nil {
				return err
			}
		}
		if err := db.AutoMigrate(logisticsTables...); err != nil {
			return err
		}
		if err := db.Model(&entities.LogisticsOperation{}).Where("status = ?", "complete").
			Updates(map[string]any{"status": entities.OperationActive, "phase": entities.PhaseDone}).Error; err != nil {
			return err
		}
		// Give the operations that were projects a phase track: loading since they were
		// created, done since their last change.
		var operations []entities.LogisticsOperation
		if err := db.Where("history IS NULL").Find(&operations).Error; err != nil {
			return err
		}
		for _, op := range operations {
			history := entities.PhaseChanges{{Phase: entities.PhaseLoading, At: op.CreatedAt.UTC()}}
			if op.Phase == entities.PhaseDone {
				history = append(history, entities.PhaseChange{Phase: entities.PhaseDone, At: op.UpdatedAt.UTC()})
			}
			if err := db.Model(&entities.LogisticsOperation{}).Where("id = ?", op.ID).UpdateColumn("history", history).Error; err != nil {
				return err
			}
		}
		return nil
	},
}

type logisticsRename struct {
	from, to string
	// Indexes gorm named after the old table, renamed so AutoMigrate finds them (Postgres).
	indexes map[string]string
}

var logisticsRenames = []logisticsRename{
	{from: "colonisation_projects", to: "logistics_operations", indexes: map[string]string{
		"colonisation_projects_pkey":               "logistics_operations_pkey",
		"idx_colonisation_projects_site_market_id": "idx_logistics_operations_site_market_id",
		"idx_colonisation_projects_status":         "idx_logistics_operations_status",
	}},
	{from: "colonisation_project_resources", to: "logistics_operation_targets", indexes: map[string]string{
		"colonisation_project_resources_pkey": "logistics_operation_targets_pkey",
	}},
	{from: "colonisation_participants", to: "logistics_participants", indexes: map[string]string{
		"colonisation_participants_pkey":        "logistics_participants_pkey",
		"idx_colonisation_participants_user_id": "idx_logistics_participants_user_id",
	}},
	{from: "colonisation_project_carriers", to: "logistics_operation_carriers", indexes: map[string]string{
		"colonisation_project_carriers_pkey":           "logistics_operation_carriers_pkey",
		"idx_colonisation_project_carriers_carrier_id": "idx_logistics_operation_carriers_carrier_id",
	}},
}

// renameLogisticsTable moves an old table to its new name. The startup AutoMigrate may have
// created the new table empty already: that one gives way. If both hold rows the migration
// stops, as merging them is a decision for a person.
func renameLogisticsTable(db *gorm.DB, r logisticsRename) error {
	migrator := db.Migrator()
	if !migrator.HasTable(r.from) {
		return nil
	}
	if migrator.HasTable(r.to) {
		var rows int64
		if err := db.Table(r.to).Count(&rows).Error; err != nil {
			return err
		}
		if rows > 0 {
			return fmt.Errorf("both %s and %s hold rows: move them by hand, then drop %s", r.from, r.to, r.from)
		}
		if err := migrator.DropTable(r.to); err != nil {
			return err
		}
	}
	if err := migrator.RenameTable(r.from, r.to); err != nil {
		return err
	}
	if migrator.HasColumn(r.to, "project_id") {
		if err := migrator.RenameColumn(r.to, "project_id", "operation_id"); err != nil {
			return err
		}
	}
	if db.Dialector.Name() == "postgres" {
		for from, to := range r.indexes {
			if err := db.Exec(fmt.Sprintf("ALTER INDEX IF EXISTS %s RENAME TO %s", from, to)).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

var logisticsTables = []any{
	&entities.LogisticsOperation{},
	&entities.OperationTarget{},
	&entities.OperationParticipant{},
	&entities.OperationCarrier{},
}
