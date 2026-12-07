// Package commodity holds the game's commodity list: Frontier's ids, journal symbols, English
// names and categories, from EDCD's FDevIDs (https://github.com/EDCD/FDevIDs). The list is
// embedded, written to the commodities table at startup and kept in memory for lookups.
package commodity

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/csv"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

//go:embed data/commodity.csv
var commodityCSV []byte

//go:embed data/rare_commodity.csv
var rareCommodityCSV []byte

var (
	mu       sync.RWMutex
	bySymbol map[string]entities.Commodity
	list     []entities.Commodity
)

func init() {
	builtin, err := Builtin()
	if err != nil {
		panic(err)
	}
	set(builtin)
}

// Builtin parses the embedded lists.
func Builtin() ([]entities.Commodity, error) {
	regular, err := parse(commodityCSV, false)
	if err != nil {
		return nil, fmt.Errorf("commodity.csv: %w", err)
	}
	rare, err := parse(rareCommodityCSV, true)
	if err != nil {
		return nil, fmt.Errorf("rare_commodity.csv: %w", err)
	}
	return append(regular, rare...), nil
}

func parse(data []byte, rare bool) ([]entities.Commodity, error) {
	r := csv.NewReader(bytes.NewReader(data))
	header, err := r.Read()
	if err != nil {
		return nil, err
	}
	col := map[string]int{}
	for i, name := range header {
		col[strings.TrimSpace(name)] = i
	}
	for _, name := range []string{"id", "symbol", "category", "name"} {
		if _, ok := col[name]; !ok {
			return nil, fmt.Errorf("missing column %q", name)
		}
	}
	var out []entities.Commodity
	for {
		row, err := r.Read()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(row[col["id"]], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("id %q: %w", row[col["id"]], err)
		}
		c := entities.Commodity{
			ID:       id,
			Symbol:   Symbol(row[col["symbol"]]),
			Name:     row[col["name"]],
			Category: row[col["category"]],
			Kind:     kindOf(row[col["category"]], rare),
		}
		out = append(out, c)
	}
}

func kindOf(category string, rare bool) entities.CommodityKind {
	switch {
	case rare:
		return entities.CommodityKindRare
	case category == "Salvage":
		return entities.CommodityKindSalvage
	case category == "NonMarketable":
		return entities.CommodityKindLimpet
	default:
		return entities.CommodityKindTrade
	}
}

// Symbol turns a journal or list name into the key used everywhere: "$Steel_name;", "Steel"
// and "steel" all become "steel".
func Symbol(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.TrimPrefix(s, "$")
	s = strings.TrimSuffix(s, ";")
	return strings.TrimSuffix(s, "_name")
}

func set(all []entities.Commodity) {
	slices.SortFunc(all, func(a, b entities.Commodity) int {
		return cmp.Or(cmp.Compare(a.Category, b.Category), cmp.Compare(a.Name, b.Name))
	})
	m := make(map[string]entities.Commodity, len(all))
	for _, c := range all {
		m[c.Symbol] = c
	}
	mu.Lock()
	bySymbol, list = m, all
	mu.Unlock()
}

// Sync writes the embedded list to the database, then loads every row (learned ones
// included) for lookups.
func Sync(ctx context.Context, db *gorm.DB) error {
	builtin, err := Builtin()
	if err != nil {
		return err
	}
	tx := db.WithContext(ctx)
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"symbol", "name", "category", "kind", "learned", "updated_at"}),
	}).CreateInBatches(builtin, 200).Error; err != nil {
		return fmt.Errorf("write commodities: %w", err)
	}
	var all []entities.Commodity
	if err := tx.Find(&all).Error; err != nil {
		return fmt.Errorf("load commodities: %w", err)
	}
	set(all)
	return nil
}

// All returns every known commodity, by category and name.
func All() []entities.Commodity {
	mu.RLock()
	defer mu.RUnlock()
	return slices.Clone(list)
}

// Lookup finds a commodity by journal symbol in any spelling.
func Lookup(symbol string) (entities.Commodity, bool) {
	mu.RLock()
	defer mu.RUnlock()
	c, ok := bySymbol[Symbol(symbol)]
	return c, ok
}

// Learn adds a commodity a journal showed but the list doesn't know yet, with the id, name and
// category the game gave. The name may be in the commander's language until the list knows it.
// Nothing happens for known symbols or without an id.
func Learn(ctx context.Context, db *gorm.DB, id int64, symbol, name, category string) error {
	symbol = Symbol(symbol)
	if _, ok := Lookup(symbol); ok || id <= 0 || symbol == "" {
		return nil
	}
	c := entities.Commodity{ID: id, Symbol: symbol, Name: cmp.Or(name, symbol), Category: category, Kind: entities.CommodityKindTrade, Learned: true}
	if err := db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&c).Error; err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	if _, ok := bySymbol[symbol]; !ok {
		bySymbol[symbol] = c
		list = append(list, c)
	}
	return nil
}
