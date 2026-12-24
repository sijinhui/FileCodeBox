package config

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

func TestPersistedConfigIsAtomicAndIndependent(t *testing.T) {
	manager := NewConfigManager(nil)
	before := manager.Get()
	_, err := manager.UpdatePersisted(map[string]interface{}{"name": "not saved"}, func(_, _ *DynamicConfig) error {
		return errors.New("database rejected write")
	})
	if err == nil || manager.Get().Name != before.Name {
		t.Fatal("failed write published configuration")
	}
	snapshot := manager.Get()
	snapshot.AllowedFileTypes[0] = ".exe"
	if manager.Get().AllowedFileTypes[0] != "*" {
		t.Fatal("snapshot mutated shared configuration")
	}
	var persisted DynamicConfig
	var wg sync.WaitGroup
	for key, value := range map[string]string{"name": "saved name", "description": "saved description"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := manager.UpdatePersisted(map[string]interface{}{key: value}, func(_, candidate *DynamicConfig) error {
				persisted = candidate.Clone()
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if persisted.Name != "saved name" || persisted.Description != "saved description" {
		t.Fatal("concurrent patches lost a field")
	}
	if current := manager.Get(); current.Name != persisted.Name || current.Description != persisted.Description {
		t.Fatal("memory and storage disagree")
	}
}

func TestArchivedStorageOptionsRoundTripAndPatchIsolation(t *testing.T) {
	cfg := DefaultDynamicConfig()
	if err := json.Unmarshal([]byte(`{"opendal_scheme":"s3","opendal_s3_bucket":"one","opendal_s3_disable_config_load":true,"opendal_s3_batch_max_operations":1000}`), cfg); err != nil {
		t.Fatal(err)
	}
	manager := NewConfigManager(cfg)
	copy := manager.Get()
	copy.LegacyStorageOptions["opendal_s3_bucket"][1] = 'X'
	if string(manager.Get().LegacyStorageOptions["opendal_s3_bucket"]) != `"one"` {
		t.Fatal("archived storage option bytes alias a published configuration")
	}
	var saved []byte
	_, err := manager.UpdatePersisted(map[string]interface{}{"opendal_s3_bucket": "two", "opendal_s3_batch_max_operations": nil}, func(_, candidate *DynamicConfig) error {
		var err error
		saved, err = json.Marshal(candidate)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	reloaded := DefaultDynamicConfig()
	if err := json.Unmarshal(saved, reloaded); err != nil {
		t.Fatal(err)
	}
	if string(reloaded.LegacyStorageOptions["opendal_scheme"]) != `"s3"` {
		t.Fatal("archived scheme was lost during an unrelated configuration update")
	}
	if string(reloaded.LegacyStorageOptions["opendal_s3_bucket"]) != `"two"` || string(reloaded.LegacyStorageOptions["opendal_s3_disable_config_load"]) != "true" || reloaded.LegacyStorageOptions["opendal_s3_batch_max_operations"] != nil {
		t.Fatalf("archived storage options were dropped or not deleted: %s", saved)
	}
	_, err = manager.UpdatePersisted(map[string]interface{}{"opendal_s3_bucket": "unsaved"}, func(_, _ *DynamicConfig) error {
		return errors.New("injected write failure")
	})
	if err == nil || string(manager.Get().LegacyStorageOptions["opendal_s3_bucket"]) != `"two"` {
		t.Fatal("failed persistence published archived storage options")
	}
}
