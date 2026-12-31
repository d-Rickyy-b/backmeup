package main

import (
	"errors"
	"fmt"

	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/akamensky/argparse"
	"github.com/bmatcuk/doublestar/v4"
	"github.com/d-Rickyy-b/backmeup/internal/archiver"
	"github.com/d-Rickyy-b/backmeup/internal/config"
)

var (
	VERBOSE bool
	DEBUG   bool
)

var (
	version = "dev"
	date    = "unknown"
)

// handleExclude checks if a given file path matches a given exclusion pattern
// It returns true if the pattern matches, otherwise it returns false
func handleExclude(filePath string, excludePattern string) bool {
	if excludePattern == "" {
		return false
	}

	filePath = filepath.ToSlash(filePath)

	if !strings.Contains(excludePattern, "/") {
		// When there is no forward slash in the pattern, we want to match a file
		lastIndex := strings.LastIndex(filePath, "/")
		filePath = filePath[lastIndex+1:]
	}

	matched, matchErr := doublestar.Match(excludePattern, filePath)

	if matched && DEBUG {
		log.Printf("Excluding path '%s' because pattern '%s' matched", filePath, excludePattern)
	}

	if matchErr != nil {
		log.Println(matchErr)
	}

	return matched
}

// Directory-only patterns apply below each source. Keep the original path
// for absolute patterns and for filters without a trailing slash.
func handleExcludes(path, source string, isDir bool, patterns []string) bool {
	for _, filter := range patterns {
		pattern, dirOnly := strings.CutSuffix(filter, "/")
		if dirOnly && (!isDir || path == source) {
			continue
		}
		target := path
		if dirOnly && source != "" && strings.Contains(pattern, "/") && !filepath.IsAbs(pattern) {
			rel, err := filepath.Rel(source, path)
			if err != nil {
				continue
			}
			target = rel
		}
		if handleExclude(target, pattern) {
			return true
		}
	}

	return false
}

// getFiles returns all file paths recursively within a certain source directory
func getFiles(sourcePath string, unit config.Unit) ([]archiver.BackupFileMetadata, error) {
	var pathsToBackup []archiver.BackupFileMetadata

	_, statErr := os.Stat(sourcePath)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			log.Printf("Source directory '%s' does not exist.\n", sourcePath)
		}

		return nil, statErr
	}

	// Recursively check directories for files. Add all that do not match the exclusion filters
	err := filepath.WalkDir(sourcePath,
		func(path string, info fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if handleExcludes(path, sourcePath, info.IsDir(), unit.Excludes) {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if info.IsDir() {
				return nil
			}

			fileMetadata := archiver.BackupFileMetadata{
				Path:           path,
				BackupBasePath: sourcePath,
			}
			pathsToBackup = append(pathsToBackup, fileMetadata)

			return nil
		})
	if err != nil {
		log.Println(err)
	}

	return pathsToBackup, err
}

// validatePath checks if a certain file/directory exists
func validatePath(path string, mustBeDir bool) bool {
	file, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			log.Printf("File '%s' does not exist.", path)
		}

		return false
	}

	if mustBeDir {
		return file.IsDir()
	}

	return true
}

// writeBackup writes the files defined by the config into the defined archive format
func writeBackup(filesToBackup []archiver.BackupFileMetadata, unit config.Unit, dryRun bool) error {
	now := time.Now()
	timeStamp := now.Format("2006-01-02_15-04")
	backupBasePath := unit.Destination

	if unit.AddSubfolder {
		newBackupBasePath := filepath.Join(unit.Destination, unit.Name)
		pathExists := validatePath(newBackupBasePath, true)

		if !pathExists {
			log.Printf("Backup path '%s' does not exist.\n", newBackupBasePath)
			mkdirErr := os.Mkdir(newBackupBasePath, 0o777)

			if mkdirErr != nil {
				log.Fatalf("Can't create backup directory '%s'", newBackupBasePath)
			}
		}

		backupBasePath = newBackupBasePath
	}

	counter := 0
	backupExists := true
	var backupArchiveName, backupArchivePath string

	for backupExists {
		if counter == 0 {
			backupArchiveName = fmt.Sprintf("%s-%s.%s", unit.Name, timeStamp, unit.ArchiveType)
		} else {
			backupArchiveName = fmt.Sprintf("%s-%s-%d.%s", unit.Name, timeStamp, counter, unit.ArchiveType)
		}

		backupArchivePath = filepath.Join(backupBasePath, backupArchiveName)

		if _, err := os.Stat(backupArchivePath); err == nil {
			// Archive already exists
			counter += 1
			continue
		} else if os.IsNotExist(err) {
			// Archive does not exist
			backupExists = false
		}

		if counter >= 100 {
			log.Panic("Can't find unused name for archive file! Aborting!")
		}
	}

	if dryRun {
		fileList := make([]string, len(filesToBackup))
		for i, file := range filesToBackup {
			fileList[i] = file.Path
		}

		log.Printf("[dry-run] Would create archive at '%s'\n", backupArchivePath)
		log.Printf("[dry-run] Archive contains the following files:\n%s\n", strings.Join(fileList, "\n"))
		log.Println("[dry-run] Exiting now")

		return nil
	}
	if err := archiver.WriteArchive(backupArchivePath, filesToBackup, unit); err != nil {
		return fmt.Errorf("could not complete archive %q: %w", backupArchivePath, err)
	}
	log.Printf("Archive created successfully at '%s'", backupArchivePath)
	return nil
}

// backupUnit runs the backup for a given unit defined in the given config.yml
func backupUnit(unit config.Unit, dryRun bool) error {
	// Start backup for a single unit. Each backup creates a single archive file
	if !unit.Enabled {
		log.Printf("Skipping backup for unit '%s' because it's disabled.\n", unit.Name)

		return nil
	}

	log.Printf("Creating backup for unit '%s'\n", unit.Name)

	var (
		filesToBackup    []archiver.BackupFileMetadata
		processedSources []string
	)

	// Check all source files from the disk in the specified source directories
	for _, sourcePath := range unit.Sources {
		sourcePath = filepath.Clean(sourcePath)

		// Prevent duplicate source paths
		for _, processedPath := range processedSources {
			if sourcePath == processedPath {
				log.Printf("Found duplicate source path '%s'. Skipping!", sourcePath)

				continue
			}
		}

		processedSources = append(processedSources, sourcePath)

		files, err := getFiles(sourcePath, unit)
		if err != nil {
			log.Printf("Error for unit '%s' while reading directory '%s'! Skipping!", unit.Name, sourcePath)

			continue
		}

		filesToBackup = append(filesToBackup, files...)
	}

	if len(filesToBackup) == 0 {
		log.Printf("No files found for sources in unit '%s'. Creating no backup!", unit.Name)

		return nil
	}

	return writeBackup(filesToBackup, unit, dryRun)
}

// isUnitInList checks if the name of a unit is in a given string slice
func isUnitInList(unit config.Unit, unitNames []string) bool {
	for _, unitName := range unitNames {
		if unit.Name == unitName {
			return true
		}
	}

	return false
}

// runBackup runs all the enabled backups defined in the given config.yml file
func runBackup(config config.Config, unitNames []string, dryRun bool) error {
	var failures []error
	unitCounter := 0
	onlySpecifiedUnits := len(unitNames) > 0

	if onlySpecifiedUnits {
		log.Printf("Argument -u provided! Only running backups for given units: %s!", strings.Join(unitNames, ", "))
	}

	for _, unit := range config.Units {
		// if unitNames contains no elements, no -u argument was provided
		if onlySpecifiedUnits {
			// Check if the unit's name is contained in the passed unitNames list
			if !isUnitInList(unit, unitNames) {
				// if not contained, the user doesn't want this unit getting backed up, so we continue
				log.Printf("Skipping backup for unit '%s', because its name wasn't provided as -u argument", unit.Name)

				continue
			}
			unitCounter++
		}

		if err := backupUnit(unit, dryRun); err != nil {
			failures = append(failures, fmt.Errorf("unit %q: %w", unit.Name, err))
		}
	}

	if onlySpecifiedUnits && unitCounter == 0 {
		log.Printf("No units found with the provided names!")
	}
	return errors.Join(failures...)
}

// A path can also be excluded because WalkDir skips a parent directory.
func excludedTestPath(path string, unit config.Unit) bool {
	isDir := strings.HasSuffix(filepath.ToSlash(path), "/")
	path = filepath.Clean(path)
	if info, err := os.Lstat(path); err == nil {
		isDir = info.IsDir()
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return handleExcludes(path, "", isDir, unit.Excludes)
	}
	inSource := false
	for _, source := range unit.Sources {
		absSource, err := filepath.Abs(source)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(absSource, absPath)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		inSource = true
		source = filepath.Clean(source)
		dir := isDir
		for !handleExcludes(filepath.Join(source, rel), source, dir, unit.Excludes) {
			if rel == "." {
				// This source includes the path, even if another one skips it.
				return false
			}
			rel = filepath.Dir(rel)
			dir = true
		}
	}
	return inSource || handleExcludes(path, "", isDir, unit.Excludes)
}

// testExclusion tests if a given path is excluded by the exclusion patterns given in the config file
func testExclusion(path string, config config.Config, unitNames []string) {
	onlySpecifiedUnits := len(unitNames) > 0
	var testedUnits []string
	var excludingUnits []string

	// Check all units
	for _, unit := range config.Units {
		// If specific units are passed via the `-u` CLI parameter, only check those and skip others
		if onlySpecifiedUnits {
			if !isUnitInList(unit, unitNames) {
				log.Printf("Skipping path exclusion test for unit '%s', because its name wasn't provided as -u argument", unit.Name)
				continue
			}
		}

		testedUnits = append(testedUnits, unit.Name)
		if excludedTestPath(path, unit) {
			excludingUnits = append(excludingUnits, unit.Name)
		}
	}
	log.Printf("Tested excludes for units: %v", strings.Join(testedUnits, ", "))

	if len(excludingUnits) > 0 {
		log.Printf("The path is excluded by these units: %s", strings.Join(excludingUnits, ", "))
	} else {
		log.Printf("Path is not excluded by any of the tested units!")
	}
}

// printVersionString prints the full version string of backmeup
func printVersionString() {
	fmt.Printf("backmeup v%s, os: %s, arch: %s, built on %s\n\n", version, runtime.GOOS, runtime.GOARCH, date)
}

func main() {
	parser := argparse.NewParser("backmeup", "The lightweight backup tool for the CLI")
	parser.ExitOnHelp(true)
	printVersion := parser.Flag("", "version", &argparse.Options{Required: false, Help: "Print out version", Default: false})
	configPath := parser.String("c", "config", &argparse.Options{Required: true, Help: "Path to the config.yml file", Default: "config.yml"})
	unitNames := parser.StringList("u", "unit", &argparse.Options{Required: false, Help: "Limit the units, defined in the config file, that should be backed up", Default: []string{}})
	testPath := parser.String("t", "test-path", &argparse.Options{Required: false, Help: "A path to test against the exclude filters defined in the config", Default: ""})
	dryRun := parser.Flag("n", "dry-run", &argparse.Options{Required: false, Help: "Run the backup in dry-run mode without actually backing up files", Default: false})
	verbose := parser.Flag("v", "verbose", &argparse.Options{Required: false, Help: "Enable verbose logging", Default: false})
	debug := parser.Flag("d", "debug", &argparse.Options{Required: false, Help: "Enable debug logging", Default: false})

	if err := parser.Parse(os.Args); err != nil {
		// In case of error print error and print usage
		// This can also be done by passing -h or --help flags
		if strings.HasSuffix(err.Error(), "is required") && *printVersion {
			printVersionString()
			os.Exit(0)
		}

		fmt.Print(parser.Usage(err))
		os.Exit(1)
	}

	// We didn't get the true values of the arguments before calling parser.Parse()
	VERBOSE = *verbose
	DEBUG = *debug

	// When the --version argument is passed, print the full version string and exit
	if *printVersion {
		printVersionString()
		os.Exit(0)
	}

	printVersionString()
	conf, err := config.ReadConfig(*configPath)
	if err != nil {
		log.Println("Error while parsing yaml config!")
		os.Exit(1)
	}

	if *testPath != "" {
		testExclusion(*testPath, conf, *unitNames)
		os.Exit(0)
	}

	log.Println("Starting backup...")
	if err := runBackup(conf, *unitNames, *dryRun); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
