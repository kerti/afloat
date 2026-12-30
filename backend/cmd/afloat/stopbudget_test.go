package main

import (
	"os"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/config"
)

// The operator compose file's grace period must outlast the longest stop at the
// default settings, with margin, or Docker's SIGKILL can cut an Alert (#430).
func TestComposeGracePeriodOutlastsTheLongestStop(t *testing.T) {
	raw, err := os.ReadFile("../../../docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\s*stop_grace_period:\s*(\S+)\s*$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("docker-compose.yml has no stop_grace_period")
	}
	grace, err := time.ParseDuration(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	field, ok := reflect.TypeOf(config.Config{}).FieldByName("ShutdownTimeout")
	if !ok {
		t.Fatal("config.Config has no ShutdownTimeout")
	}
	timeout, err := time.ParseDuration(field.Tag.Get("envDefault"))
	if err != nil {
		t.Fatal(err)
	}
	longest := timeout + backgroundStopBudget
	if grace < longest+5*time.Second {
		t.Errorf("stop_grace_period %s leaves under 5s over the longest stop, %s", grace, longest)
	}
}
