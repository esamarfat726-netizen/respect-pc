package main

import (
	"encoding/json"
	"os"
)

func saveReportJSON(report ScanReport, directory string) (string, error) {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(directory, "PC-Checker-Report-*.json")
	if err != nil {
		return "", err
	}
	path := file.Name()
	if _, err = file.Write(data); err == nil {
		err = file.Close()
	} else {
		_ = file.Close()
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}