// example:file

package main

import "time"

func fillResources(p *person) {
	// In how many days some of them are looked at again.
	reviews := map[string]int{"Front door lock": 14, "Water leak sensor": 30, "Solar inverter": 180}
	ids := map[string]string{}
	for _, r := range []struct {
		name, description string
		tags              []string
		enabled           bool
	}{
		{"Front door lock", "Opens with a code and tells when it was used.", []string{"door", "security"}, true},
		{"Garage door", "Closes by itself at 22:00.", []string{"door", "garage"}, true},
		{"Hallway camera", "Records movement and keeps it for 14 days.", []string{"camera", "security"}, true},
		{"Garden camera", "Looks at the bird feeder.", []string{"camera", "garden"}, false},
		{"Greenhouse heater", "Keeps at least 8 °C.", []string{"garden", "heating"}, true},
		{"Living room thermostat", "21 °C in the day, 18 °C at night.", []string{"heating"}, true},
		{"Bedroom thermostat", "Follows the living room, two degrees lower.", []string{"heating"}, true},
		{"Rain sensor", "Stops the sprinklers.", []string{"garden", "sensor"}, true},
		{"Sprinklers", "Every second morning from May to September.", []string{"garden"}, false},
		{"Water leak sensor", "Below the washing machine.", []string{"kitchen", "sensor"}, true},
		{"Kitchen lights", "Go on with movement after sunset.", []string{"kitchen", "light"}, true},
		{"Porch light", "From sunset to 23:30.", []string{"garden", "light"}, true},
		{"Desk lamp", "", []string{"light", "office"}, true},
		{"Printer", "Prints on both sides unless told otherwise.", []string{"network", "office"}, true},
		{"Access point upstairs", "Also covers the balcony.", []string{"network"}, true},
		{"Access point garage", "Only for the camera and the door.", []string{"garage", "network"}, true},
		{"Backup disk", "Copies of all computers, every night.", []string{"network", "office"}, true},
		{"Car charger", "Charges when power is cheap.", []string{"energy", "garage"}, true},
		{"Solar inverter", "6 kW, on the south side of the roof.", []string{"energy"}, true},
		{"Power meter", "Reads the main line every ten seconds.", []string{"energy", "sensor"}, true},
		{"Coffee machine", "Warm at 06:45 on weekdays.", []string{"kitchen"}, true},
		{"Test plug", "To try things out.", []string{"office"}, false},
	} {
		var made struct {
			ID string `json:"id"`
		}
		body := object{"name": r.name, "description": r.description, "tags": r.tags, "enabled": r.enabled}
		if days, ok := reviews[r.name]; ok {
			body["review_at"] = time.Now().AddDate(0, 0, days).Truncate(time.Hour)
		}
		p.post("/resources", body, &made)
		ids[r.name] = made.ID
	}
	// So that the history has more than new things in it.
	p.put("/resources/"+ids["Garden camera"], object{"name": "Garden camera", "description": "Looks at the bird feeder. Off until its battery is replaced.", "tags": []string{"camera", "garden"}, "enabled": false})
	p.put("/resources/"+ids["Car charger"], object{"name": "Car charger", "description": "Charges when power is cheap.", "tags": []string{"car", "energy", "garage"}, "enabled": true})
	p.delete("/resources/" + ids["Test plug"])
}
