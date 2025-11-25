package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/grandcat/zeroconf"
)

var debug bool

func debugf(format string, args ...any) {
	if debug {
		fmt.Printf(format, args...)
	}
}

type Light struct {
	On          int `json:"on"`
	Brightness  int `json:"brightness"`
	Temperature int `json:"temperature"`
}

type LightsResponse struct {
	NumberOfLights int     `json:"numberOfLights"`
	Lights         []Light `json:"lights"`
}

type AccessoryInfo struct {
	DisplayName string `json:"displayName"`
}

type Device struct {
	Name string
	Addr string
}

func discoverLights(ctx context.Context, onFound func(Device)) error {
	seen := make(map[string]bool)
	var mu sync.Mutex
	var wg sync.WaitGroup

	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		return fmt.Errorf("failed to create resolver: %w", err)
	}

	entries := make(chan *zeroconf.ServiceEntry)
	done := make(chan struct{})

	go func() {
		for entry := range entries {
			if len(entry.AddrIPv4) == 0 {
				continue
			}
			addr := fmt.Sprintf("%s:%d", entry.AddrIPv4[0], entry.Port)
			mu.Lock()
			if seen[addr] {
				mu.Unlock()
				continue
			}
			seen[addr] = true
			mu.Unlock()

			wg.Add(1)
			go func(dev Device) {
				defer wg.Done()
				onFound(dev)
			}(Device{Name: entry.Instance, Addr: addr})
		}
		close(done)
	}()

	err = resolver.Browse(ctx, "_elg._tcp", "local.", entries)
	if err != nil {
		return fmt.Errorf("mDNS browse failed: %w", err)
	}

	<-ctx.Done()
	<-done // Wait for all entries to be processed from channel
	wg.Wait()
	return nil
}

func getAccessoryInfo(addr string) (*AccessoryInfo, error) {
	resp, err := http.Get(fmt.Sprintf("http://%s/elgato/accessory-info", addr))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var info AccessoryInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, err
	}
	return &info, nil
}

func getLights(addr string) (*LightsResponse, error) {
	resp, err := http.Get(fmt.Sprintf("http://%s/elgato/lights", addr))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var lights LightsResponse
	if err := json.NewDecoder(resp.Body).Decode(&lights); err != nil {
		return nil, err
	}
	return &lights, nil
}

func setLights(addr string, lights *LightsResponse) error {
	data, err := json.Marshal(lights)
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPut, fmt.Sprintf("http://%s/elgato/lights", addr), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}
	return nil
}

func kelvinToMired(kelvin int) int {
	return 1000000 / kelvin
}

func miredToKelvin(mired int) int {
	return 1000000 / mired
}

func main() {
	lightFlag := flag.String("light", "", "Turn lights on or off (on/off)")
	brightnessFlag := flag.Int("brightness", -1, "Set brightness (3-100)")
	tempFlag := flag.Int("temp", -1, "Set color temperature in Kelvin (2900-7000)")
	onlyFlag := flag.String("only", "", "Only target specific lights (comma-separated names)")
	debugFlag := flag.Bool("debug", false, "Enable debug output")
	flag.Parse()

	debug = *debugFlag

	// Build filter set from -only flag
	var onlyNames map[string]bool
	if *onlyFlag != "" {
		onlyNames = make(map[string]bool)
		for _, name := range strings.Split(*onlyFlag, ",") {
			onlyNames[strings.TrimSpace(name)] = true
		}
	}

	// Check if any action flags were provided
	hasAction := *lightFlag != "" || *brightnessFlag >= 0 || *tempFlag >= 0

	// For status display, we need to collect all lights first
	// For actions, we can process as we discover
	if !hasAction {
		showStatus(onlyNames)
		return
	}

	// Process lights as they're discovered
	debugf("Discovering lights...\n")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var found int
	var mu sync.Mutex
	err := discoverLights(ctx, func(dev Device) {
		if processLight(dev, onlyNames, *lightFlag, *brightnessFlag, *tempFlag) {
			mu.Lock()
			found++
			mu.Unlock()
		}
	})

	if err != nil {
		fmt.Fprintf(os.Stderr, "Error discovering lights: %v\n", err)
		os.Exit(1)
	}

	if found == 0 {
		fmt.Println("No lights found")
	}
}

func showStatus(onlyNames map[string]bool) {
	debugf("Discovering lights...\n")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	type lightInfo struct {
		name  string
		state *LightsResponse
	}
	var lights []lightInfo

	discoverLights(ctx, func(dev Device) {
		info, err := getAccessoryInfo(dev.Addr)
		if err != nil {
			debugf("Warning: could not get info for %s: %v\n", dev.Addr, err)
			return
		}

		if onlyNames != nil && !onlyNames[info.DisplayName] {
			return
		}

		state, err := getLights(dev.Addr)
		if err != nil {
			debugf("Warning: could not get state for %s: %v\n", dev.Addr, err)
			return
		}

		lights = append(lights, lightInfo{name: info.DisplayName, state: state})
	})

	if len(lights) == 0 {
		fmt.Println("No lights found")
		return
	}

	fmt.Printf("%-20s %-6s %-12s %-12s\n", "NAME", "STATE", "BRIGHTNESS", "TEMP (K)")
	fmt.Println(strings.Repeat("-", 54))
	for _, l := range lights {
		if len(l.state.Lights) > 0 {
			light := l.state.Lights[0]
			state := "off"
			if light.On == 1 {
				state = "on"
			}
			fmt.Printf("%-20s %-6s %-12d %-12d\n", l.name, state, light.Brightness, miredToKelvin(light.Temperature))
		}
	}
}

func processLight(dev Device, onlyNames map[string]bool, lightFlag string, brightness, temp int) bool {
	info, err := getAccessoryInfo(dev.Addr)
	if err != nil {
		debugf("Warning: could not get info for %s: %v\n", dev.Addr, err)
		return false
	}

	if onlyNames != nil && !onlyNames[info.DisplayName] {
		return false
	}

	state, err := getLights(dev.Addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not get state for %s: %v\n", dev.Addr, err)
		return false
	}

	if len(state.Lights) == 0 {
		return false
	}

	light := &state.Lights[0]

	// Apply on/off
	if lightFlag == "on" {
		light.On = 1
	} else if lightFlag == "off" {
		light.On = 0
	}

	// Apply brightness
	if brightness >= 3 && brightness <= 100 {
		light.Brightness = brightness
	}

	// Apply temperature
	if temp >= 2900 && temp <= 7000 {
		light.Temperature = kelvinToMired(temp)
	}

	if err := setLights(dev.Addr, state); err != nil {
		fmt.Fprintf(os.Stderr, "Error updating %s: %v\n", info.DisplayName, err)
		return false
	}

	stateStr := "off"
	if light.On == 1 {
		stateStr = "on"
	}
	fmt.Printf("Updated %s: %s, brightness=%d, temp=%dK\n",
		info.DisplayName, stateStr, light.Brightness, miredToKelvin(light.Temperature))
	return true
}
