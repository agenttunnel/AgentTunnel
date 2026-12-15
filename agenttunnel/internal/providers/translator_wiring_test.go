package providers

import (
	"reflect"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// TestBuiltinDriversUseTheirHarnessTranslator pins the translator each shipped
// driver hands the runner. A driver wired to another harness's grammar still
// builds, but silently drops that harness's frames.
func TestBuiltinDriversUseTheirHarnessTranslator(t *testing.T) {
	want := map[contracts.Harness]Translator{
		contracts.HarnessClaude:      ClaudeTranslator{},
		contracts.HarnessOpenCode:    OpenCodeTranslator{},
		contracts.HarnessPi:          PiTranslator{},
		contracts.HarnessCodex:       CodexTranslator{},
		contracts.HarnessCommandCode: CommandCodeTranslator{},
	}
	drivers := BuiltinDrivers()
	if len(drivers) != len(want) {
		t.Fatalf("drivers = %d, want %d", len(drivers), len(want))
	}
	for _, drv := range drivers {
		generic, ok := drv.(*GenericDriver)
		if !ok {
			t.Fatalf("%s: driver is %T, want *GenericDriver", drv.Harness(), drv)
		}
		wantTranslator, ok := want[drv.Harness()]
		if !ok {
			t.Fatalf("%s: no expected translator", drv.Harness())
		}
		got, wantType := reflect.TypeOf(generic.translator), reflect.TypeOf(wantTranslator)
		if got != wantType {
			t.Errorf("%s: translator = %v, want %v", drv.Harness(), got, wantType)
		}
	}
}
