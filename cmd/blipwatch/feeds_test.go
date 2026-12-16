package main

import (
	"reflect"
	"testing"
	"time"

	"github.com/Tdude/blipwatch/internal/feeds/adsb"
	"github.com/Tdude/blipwatch/internal/feeds/barents"
	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/keeper"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/store"
)

func TestFeedSettings(t *testing.T) {
	plain, err := readFeedSettings(env(nil))
	if err != nil || !plain.planes || plain.norway() || plain.idlePlanes != 300*time.Second || plain.idleNorway != 120*time.Second ||
		plain.digitrafficUser != digitraffic.DefaultUser {
		t.Errorf("defaults: %+v %v", plain, err)
	}
	if !reflect.DeepEqual(plain.sources(), []string{digitraffic.Attribution, adsb.Attribution}) {
		t.Errorf("credits: %v", plain.sources())
	}
	set, err := readFeedSettings(env(map[string]string{"BLIPWATCH_PLANES": "0", "BLIPWATCH_IDLE_PLANES_SECONDS": "600",
		"BLIPWATCH_IDLE_NORWAY_SECONDS": "45", barents.IDVariable: "me", barents.SecretVariable: "made-up"}))
	if err != nil || set.planes || !set.norway() || set.idlePlanes != 10*time.Minute || set.idleNorway != 45*time.Second {
		t.Errorf("set: %v", err)
	}
	if !reflect.DeepEqual(set.sources(), []string{digitraffic.Attribution, barents.Attribution}) {
		t.Errorf("credits: %v", set.sources())
	}
	if plain.weather != weatherOn || set.weather != weatherOn {
		t.Error("the weather is not on by default")
	}
	if private, err := readFeedSettings(env(map[string]string{"BLIPWATCH_WEATHER": "private"})); err != nil || private.weather != weatherPrivate {
		t.Errorf("private weather: %v", err)
	}
	if _, err := readFeedSettings(env(map[string]string{"BLIPWATCH_WEATHER": "sunny"})); err == nil {
		t.Error("an unknown weather setting was accepted")
	}
	if keyed, err := readFeedSettings(env(map[string]string{"BLIPWATCH_ADSB_KEY": " made-up ", "BLIPWATCH_PLANES_PER_DAY": "1000"})); err != nil ||
		keyed.adsbKey != "made-up" || keyed.planesPerDay != 1000 || plain.adsbKey != "" || plain.planesPerDay != adsb.DefaultPerDay {
		t.Errorf("the aircraft feed's key and budget: %v", err)
	}
	for _, bad := range []string{"0", "-5", "lots"} {
		if _, err := readFeedSettings(env(map[string]string{"BLIPWATCH_PLANES_PER_DAY": bad})); err == nil {
			t.Errorf("a budget of %q was accepted", bad)
		}
	}
	for _, bad := range []string{"0", "-5", "soon", "999999"} {
		if _, err := readFeedSettings(env(map[string]string{"BLIPWATCH_IDLE_PLANES_SECONDS": bad})); err == nil {
			t.Errorf("an idle pause of %q was accepted", bad)
		}
	}
}

func TestHalfACredentialIsRefusedAtStart(t *testing.T) {
	for _, name := range []string{barents.IDVariable, barents.SecretVariable} {
		if _, err := readFeedSettings(env(map[string]string{name: "made-up"})); err == nil {
			t.Errorf("%s alone was accepted", name)
		}
	}
}

func TestThePictureIsKeptAndComesBackWithItsAge(t *testing.T) {
	db, err := store.Open(store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	kept, before := store.NewKept(db), picture.New(false)
	watch := keeper.New(time.Minute, time.Now)
	if _, restored := restorePicture(before, kept, watch, 1000); restored {
		t.Error("restored from nothing")
	}
	digitraffic.Apply(before, "vessels-v2/1/metadata", []byte(`{"name": "KEPT", "type": 70}`), nil)
	digitraffic.Apply(before, "vessels-v2/1/location", []byte(`{"lat": 60, "lon": 25, "sog": 5, "time": 990}`), nil)
	before.SetPlanes([]picture.Blip{{ID: "plane:a", Domain: "plane", Name: "SAS1", Lat: 60, Lon: 18, Time: 990}})
	savePicture(before, kept, 1000)
	savePicture(before, kept, 1010) // again: the newer one replaces the older

	after := picture.New(false)
	age, restored := restorePicture(after, kept, watch, 1100)
	if !restored || age != 90 || len(after.Snapshot(1100)) != 2 || after.Snapshot(1100)[0].Name != "KEPT" {
		t.Errorf("age %v, restored %v, ships %+v", age, restored, after.Snapshot(1100))
	}
	if heard, known := watch.LastHeard(digitraffic.Source); !known || heard != 1010 {
		t.Errorf("the feed counts as heard at %v", heard)
	}
	old := picture.New(false)
	if _, restored := restorePicture(old, kept, watch, 1010+keptTooOld+1); restored {
		t.Error("a picture older than any ship may be was restored")
	}
	if shown := old.Snapshot(1010 + keptTooOld + 1); len(shown) != 1 || shown[0].Name != "SAS1" {
		t.Errorf("only the aircraft should be back from an old picture: %+v", shown)
	}
	if err := kept.Put(pictureKey, 1010, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	if _, restored := restorePicture(picture.New(false), kept, watch, 1100); restored {
		t.Error("a broken kept picture was restored")
	}
}
