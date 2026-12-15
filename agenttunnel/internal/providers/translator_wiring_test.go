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
		wantTranslator, ok := want[drv.Harness()]
		if !ok {
			t.Fatalf("%s: no expected translator", drv.Harness())
		}
		_, translator, err := drv.BuildInvocation(SessionSpec{Prompt: "hi"})
		if err != nil {
			t.Fatalf("%s: BuildInvocation: %v", drv.Harness(), err)
		}
		if got, wantType := reflect.TypeOf(translator), reflect.TypeOf(wantTranslator); got != wantType {
			t.Errorf("%s: translator = %v, want %v", drv.Harness(), got, wantType)
		}
	}
}
