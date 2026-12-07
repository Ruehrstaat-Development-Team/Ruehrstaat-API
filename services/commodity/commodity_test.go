package commodity

import (
	"context"
	"testing"

	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestBuiltinList(t *testing.T) {
	all, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[entities.CommodityKind]int{}
	for _, c := range all {
		kinds[c.Kind]++
	}
	// FDevIDs as of 2026-09-02: 172 trade commodities, 96 salvage, limpets and 142 rare goods.
	if len(all) < 400 || kinds[entities.CommodityKindTrade] < 170 || kinds[entities.CommodityKindRare] < 140 || kinds[entities.CommodityKindLimpet] != 1 {
		t.Fatalf("list has %d commodities: %v", len(all), kinds)
	}
}

func TestLookupTakesEverySpelling(t *testing.T) {
	for _, name := range []string{"$steel_name;", "$Steel_name;", "Steel", "steel", " steel "} {
		c, ok := Lookup(name)
		if !ok || c.Name != "Steel" || c.Category != "Metals" {
			t.Fatalf("Lookup(%q) = %+v, %v", name, c, ok)
		}
	}
	if c, _ := Lookup("liquidoxygen"); c.Name != "Liquid oxygen" || c.Category != "Chemicals" || c.Kind != entities.CommodityKindTrade {
		t.Fatalf("liquid oxygen = %+v", c)
	}
	if c, _ := Lookup("drones"); c.Kind != entities.CommodityKindLimpet {
		t.Fatalf("limpets = %+v", c)
	}
	if c, _ := Lookup("onionhead"); c.Kind != entities.CommodityKindRare {
		t.Fatalf("onionhead = %+v", c)
	}
	if _, ok := Lookup("unobtainium"); ok {
		t.Fatal("unknown commodity found")
	}
}

func TestSyncWritesTheListAndKeepsLearnedOnes(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&entities.Commodity{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		builtin, _ := Builtin()
		set(builtin)
	})
	ctx := context.Background()
	if err := Sync(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := Learn(ctx, db, 129999999, "$NewOre_name;", "Neues Erz", "Minerals"); err != nil {
		t.Fatal(err)
	}
	if err := Learn(ctx, db, 1, "steel", "Stahl", "Metalle"); err != nil {
		t.Fatal(err)
	}
	// A second start writes the list again and still knows the learned one.
	if err := Sync(ctx, db); err != nil {
		t.Fatal(err)
	}
	var count int64
	db.Model(&entities.Commodity{}).Count(&count)
	builtin, _ := Builtin()
	if int(count) != len(builtin)+1 {
		t.Fatalf("%d rows, want %d", count, len(builtin)+1)
	}
	if c, ok := Lookup("newore"); !ok || !c.Learned || c.Name != "Neues Erz" {
		t.Fatalf("learned = %+v, %v", c, ok)
	}
	if c, _ := Lookup("steel"); c.Name != "Steel" || c.Learned {
		t.Fatalf("steel = %+v", c)
	}
}
