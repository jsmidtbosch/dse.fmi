// Copyright 2024 Robert Bosch GmbH
//
// SPDX-License-Identifier: Apache-2.0

package generate

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/boschglobal/dse.clib/extra/go/command/log"
	"github.com/boschglobal/dse.clib/extra/go/file/handler/kind"
	"github.com/boschglobal/dse.clib/extra/go/file/index"

	"github.com/boschglobal/dse.fmi/extra/tools/fmi/pkg/file/operations"
	"github.com/boschglobal/dse.fmi/extra/tools/fmi/pkg/fmi"
	"github.com/boschglobal/dse.fmi/extra/tools/fmi/pkg/fmi/fmi2"
	"github.com/boschglobal/dse.fmi/extra/tools/fmi/pkg/fmi/fmi3"
	schema_kind "github.com/boschglobal/dse.schemas/code/go/dse/kind"
)

type GenModelCFmuCommand struct {
	commandName string
	fs          *flag.FlagSet

	simpath      string
	platform     string
	signalGroups string
	name         string
	version      string
	fmiVersion   string
	uuid         string
	outdir       string
	fmiPackage   string
	logLevel     int

	// Model parameter
	startTime float64
	stepSize  float64

	libRootPath     string
	modelIdentifier string
}

func NewModelCFmuCommand(name string) *GenModelCFmuCommand {
	c := &GenModelCFmuCommand{commandName: name, fs: flag.NewFlagSet(name, flag.ExitOnError)}
	c.fs.StringVar(&c.simpath, "sim", "/sim", "Path to simulation (Simer layout)")
	c.fs.StringVar(&c.platform, "platform", "linux-amd64", "Platform of FMU to generate")
	c.fs.StringVar(&c.signalGroups, "signalgroups", "", "Signal Groups to export as FMU variables, default is all, specify with comma-separated-list")
	c.fs.StringVar(&c.name, "name", "", "Name of the FMU")
	c.fs.StringVar(&c.version, "version", "0.0.1", "Version to assign to the FMU")
	c.fs.StringVar(&c.uuid, "uuid", "11111111-2222-3333-4444-555555555555", "UUID to assign to the FMU, set to '' to generate a new UUID")
	c.fs.StringVar(&c.outdir, "outdir", "/out", "Output directory for the FMU file")
	c.fs.StringVar(&c.fmiVersion, "fmiVersion", "2", "Modelica FMI Version")
	c.fs.StringVar(&c.fmiPackage, "fmiPackage", "", "Fmi Package path")
	c.fs.IntVar(&c.logLevel, "log", 4, "Loglevel")

	// Supports unit testing.
	c.fs.StringVar(&c.libRootPath, "libroot", "/usr/local", "System lib root path (where lib & lib32 directory are found)")

	// Default values
	c.startTime = 0.0
	c.stepSize = 0.0005

	return c
}

func (c GenModelCFmuCommand) Name() string {
	return c.commandName
}

func (c GenModelCFmuCommand) FlagSet() *flag.FlagSet {
	return c.fs
}

func (c *GenModelCFmuCommand) Parse(args []string) error {
	return c.fs.Parse(args)
}

func (c *GenModelCFmuCommand) Run() error {
	slog.SetDefault(log.NewLogger(c.logLevel))
	if len(c.uuid) == 0 {
		c.uuid = uuid.New().String()
	}
	if len(c.fmiPackage) == 0 {
		c.fmiPackage = filepath.Join("/package", c.platform, "fmimodelc")
	}
	c.modelIdentifier = fmt.Sprintf("fmi%smodelcfmu", c.fmiVersion)

	// Index the simulation files, layout is partly fixed:
	//	<simpath>/data/simulation.yaml
	//	<simpath>/...
	fmt.Fprintf(flag.CommandLine.Output(), "Scanning simulation (%s) ...\n", c.simpath)
	var index = index.NewYamlFileIndex()
	index.Scan(c.simpath)
	if len(index.DocMap["Stack"]) != 1 {
		return fmt.Errorf("simulation folder contains %d Stacks, expected 1", len(index.DocMap["Stack"]))
	}
	stackDoc := index.DocMap["Stack"][0]
	if stackDoc.File != filepath.Join(c.simpath, "data/simulation.yaml") {
		// This constraint is hard coded in fmi2fmu.c.
		return fmt.Errorf("simulation layout incorrect, Stack should be in file data/simulation.yaml (is in: %s)", stackDoc.File)
	}

	// Check the SignalGroups, before any output is created.
	if err := validateSharedSignals(index, true); err != nil {
		return err
	}

	// Build the FMU file layout.
	fmuOutDir := filepath.Join(c.outdir, c.name)
	fmt.Fprintf(flag.CommandLine.Output(), "Build the FMU file layout (%s) ...\n", fmuOutDir)
	if err := os.RemoveAll(fmuOutDir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(fmuOutDir, "resources", "sim"), os.ModePerm); err != nil {
		return err
	}

	fmuBinDir := fmi.GetFmuBinaryDirName(c.platform, c.fmiVersion)
	if fmuBinDir == "" {
		return fmt.Errorf("platform not supported (%s)", c.platform)
	}
	fmuBinPath := filepath.Join(fmuOutDir, "binaries", fmuBinDir)
	if err := os.MkdirAll(fmuBinPath, os.ModePerm); err != nil {
		return fmt.Errorf("could not create FMU binaries directory (%v)", err)
	}

	// Copy the necessary binaries from the FMI package.
	// libfmi2modelcfmu.so => fmi2modelcfmu.so
	src := fmi.GetFmuLibPath(c.fmiPackage, fmt.Sprintf("lib%s", c.modelIdentifier), c.platform)
	if _, err := os.Stat(src); err != nil {
		// Also try without "lib" prefix.
		src = fmi.GetFmuLibPath(c.fmiPackage, c.modelIdentifier, c.platform)
	}
	tgt := fmi.GetFmuBinPath(fmuBinPath, c.modelIdentifier, c.platform)
	if err := operations.Copy(src, tgt); err != nil {
		return fmt.Errorf("could not copy FMU binary (%v)", err)
	}
	// libmodelc.so => libmodelc.so
	src = fmi.GetFmuLibPath(c.fmiPackage, "../../lib/libmodelc", c.platform)
	tgt = fmi.GetFmuBinPath(fmuBinPath, "libmodelc", c.platform)
	if err := operations.Copy(src, tgt); err != nil {
		return fmt.Errorf("could not copy modelc binary (%v)", err)
	}
	// /sim => resources/sim
	if err := operations.CopyDirectory(c.simpath, filepath.Join(fmuOutDir, "resources", "sim")); err != nil {
		return fmt.Errorf("could not copy FMU resources (%v)", err)
	}
	// /licenses => resources/licenses
	if _, err := os.Stat(fmi.GetFmuLicensesPath()); err == nil {
		if err := operations.CopyDirectory(fmi.GetFmuLicensesPath(), filepath.Join(fmuOutDir, "resources/licenses")); err != nil {
			return fmt.Errorf("could not copy licenses (%v)", err)
		}
	}

	// Construct the FMU Model Description.
	fmuModelDescriptionFilename := filepath.Join(fmuOutDir, "modelDescription.xml")
	fmt.Fprintf(flag.CommandLine.Output(), "Create FMU Model Description (%s) ...\n", fmuModelDescriptionFilename)
	scalarGroups, binaryGroups := mergedSignalGroups(index, c.signalGroups)
	fmuXml := c.createFmuXml(c.name, c.uuid, c.version, slices.Concat(variableNames(scalarGroups), binaryGroups))
	if err := writeXml(fmuXml, fmuModelDescriptionFilename); err != nil {
		return fmt.Errorf("could not generate the FMU Model Description (%v)", err)
	}

	// Produce the FMU.
	fmuFilename := fmuOutDir + ".fmu"
	fmt.Fprintf(flag.CommandLine.Output(), "Create FMU Package (%s) ...\n", fmuFilename)
	if err := operations.Zip(fmuOutDir, fmuFilename); err != nil {
		return fmt.Errorf("could not create FMU (%v)", err)
	}

	return nil
}

func (c *GenModelCFmuCommand) createFmuXml(name string, uuid string, version string, signalGroups []schema_kind.SignalGroup) interface{} {

	fmiConfig := fmi.FmiConfig{
		Name:            name,
		UUID:            uuid,
		Version:         version,
		Description:     fmt.Sprintf("Model: %s, via FMI ModelC FMU (using DSE ModelC Runtime).", name),
		StartTime:       c.startTime,
		StepSize:        c.stepSize,
		GenerationTool:  "DSE FMI - ModelC FMU",
		FmiVersion:      c.fmiVersion,
		ModelIdentifier: c.modelIdentifier,
	}
	switch fmiConfig.FmiVersion {
	case "2":
		fmuXml := fmi2.ModelDescription{}
		if err := fmi2.SetGeneralFmuXmlFields(fmiConfig, &fmuXml); err != nil {
			return err
		}
		if _, err := fmi2.VariablesFromSignalGroupObject(&fmuXml, signalGroups); err != nil {
			return err
		}
		return fmuXml
	case "3":
		fmuXml := fmi3.ModelDescription{}
		if err := fmi3.SetGeneralFmuXmlFields(fmiConfig, &fmuXml); err != nil {
			return err
		}
		fmi3.AddTimeVariable(&fmuXml)
		if _, err := fmi3.VariablesFromSignalGroupObject(&fmuXml, signalGroups); err != nil {
			return err
		}
		return fmuXml
	}
	return nil
}

type GenModelCFmuAnnotationCommand struct {
	commandName string
	fs          *flag.FlagSet

	simpath      string
	signalGroups string
	mappingFile  string
	ruleFile     string
	ruleset      string
	fmiVersion   string
	logLevel     int

	index     *index.YamlFileIndex
	work      *index.YamlFileIndex // Copy of the SignalGroups, the originals are not changed.
	annotated map[int]bool         // Indexes of the annotated SignalGroups.
	vref      int                  // Increment before use (i.e. 1, 2, 3...)
}

type Ruleset struct {
	rules [][]string
}

func NewGenModelCFmuAnnotationCommand(name string) *GenModelCFmuAnnotationCommand {
	c := &GenModelCFmuAnnotationCommand{commandName: name, fs: flag.NewFlagSet(name, flag.ExitOnError)}
	c.fs.StringVar(&c.simpath, "sim", "/sim", "Path to simulation (Simer layout)")
	c.fs.StringVar(&c.signalGroups, "signalgroups", "", "Signal Groups to annotate, default is all, specify with comma-separated-list")
	c.fs.StringVar(&c.mappingFile, "mapping", "", "mapping file")
	c.fs.StringVar(&c.ruleFile, "rule", "", "rules in a csv format")
	c.fs.StringVar(&c.ruleset, "ruleset", "", "use a predefined set of rules ('signal-direction')")
	c.fs.StringVar(&c.fmiVersion, "fmiVersion", "2", "Modelica FMI Version of the FMU (the text encoding of binary signals is only annotated for FMI 2)")
	c.fs.IntVar(&c.logLevel, "log", 4, "Loglevel")

	return c
}

func (c GenModelCFmuAnnotationCommand) Name() string {
	return c.commandName
}

func (c GenModelCFmuAnnotationCommand) FlagSet() *flag.FlagSet {
	return c.fs
}

func (c *GenModelCFmuAnnotationCommand) Parse(args []string) error {
	return c.fs.Parse(args)
}

func (c *GenModelCFmuAnnotationCommand) Run() error {
	slog.SetDefault(log.NewLogger(c.logLevel))

	// Check if necessary parameters are present and valid.
	if len(c.simpath) == 0 {
		return fmt.Errorf("nothing to do, provide simpath")
	}
	if c.fmiVersion != "2" && c.fmiVersion != "3" {
		return fmt.Errorf("unsupported FMI version: %q", c.fmiVersion)
	}
	c.index = index.NewYamlFileIndex()
	c.annotated = map[int]bool{}
	ruleset, err := c.getRuleset()
	if err != nil {
		return err
	}
	c.index.Scan(c.simpath)
	if len(c.index.DocMap["Stack"]) != 1 {
		return fmt.Errorf("simulation folder contains %d Stacks, expected 1", len(c.index.DocMap["Stack"]))
	}
	// The SignalGroups of a previous run are replaced, they are not an input.
	generated := c.generatedFiles()
	if len(ruleset.rules) > 0 {
		if err := c.checkGeneratedFiles(generated); err != nil {
			return err
		}
	}
	c.work = copySignalGroups(c.index, generated)

	// Generate the annotations (on the copies) and the merged SignalGroups.
	if err := c.runAnnotateSignalGroups(); err != nil {
		return err
	}
	resolveSharedSignals(c.work, c.annotated)
	c.assignVariables()
	if err := validateSharedSignals(c.work, false); err != nil {
		return err
	}
	if len(ruleset.rules) > 0 {
		if err := c.writeMergedSignalGroups(generated); err != nil {
			return err
		}
	}
	if err := c.runAnnotateStack(); err != nil {
		return err
	}
	return c.index.Save()
}

func (c *GenModelCFmuAnnotationCommand) runAnnotateStack() error {
	if len(c.index.DocMap["Stack"]) != 1 {
		return fmt.Errorf("simulation folder contains %d Stacks, expected 1", len(c.index.DocMap["Stack"]))
	}
	stackDoc := &c.index.DocMap["Stack"][0]
	stackSpec := stackDoc.Spec.(*schema_kind.StackSpec)
	if stackDoc.Metadata.Annotations == nil {
		a := schema_kind.Annotations{}
		stackDoc.Metadata.Annotations = a
	}

	// Model Names, annotation: model_runtime__model_inst (',' string).
	modelNames := []string{}
	if stackSpec.Models != nil {
		for _, model := range *stackSpec.Models {
			if model.Name == "simbus" {
				continue
			}
			modelNames = append(modelNames, model.Name)
		}
	}
	stackDoc.Metadata.Annotations["model_runtime__model_inst"] = strings.Join(modelNames, ",")

	// Yaml Files, annotation: model_runtime__yaml_files (list).
	// Sorted, the order of the files sets the precedence of repeated signals.
	yamlFiles := []string{}
	for file := range c.index.FileMap {
		if f, err := filepath.Rel(c.simpath, file); err == nil {
			yamlFiles = append(yamlFiles, f)
			fmt.Fprintf(flag.CommandLine.Output(), "Model Runtime YAML File: %s -> %s\n", file, f)
		}
	}
	slices.Sort(yamlFiles)
	stackDoc.Metadata.Annotations["model_runtime__yaml_files"] = yamlFiles

	c.index.Updated(stackDoc.File)
	return nil
}

func (c *GenModelCFmuAnnotationCommand) runAnnotateSignalGroups() error {
	filter := []string{}
	if len(c.signalGroups) > 0 {
		filter = strings.Split(c.signalGroups, ",")
	}
	if signalGroupDocs, ok := c.work.DocMap["SignalGroup"]; ok {
		for i, doc := range signalGroupDocs {
			if len(filter) > 0 && !slices.Contains(filter, doc.Metadata.Name) {
				continue
			}
			if _, ok := (doc.Metadata.Labels)["index"]; ok {
				// Don't annotate 'index' SignalGroups.
				continue
			}
			fmt.Fprintf(flag.CommandLine.Output(), "Annotate SignalGroup: %s (%s)\n", doc.Metadata.Name, doc.File)
			signalGroupDoc := &c.work.DocMap["SignalGroup"][i]
			c.annotated[i] = true
			if err := c.annotateSignalgroup(signalGroupDoc); err != nil {
				return err
			}
		}
	}
	return nil
}

func lookupSimBusChannelName(index *index.YamlFileIndex, sgDoc *kind.KindDoc) (string, error) {
	/*
		For the specified Channel, search for a Model Instance with a Channel that
		as the same Selector/Label set.
		If a Model Instance has a Channel _without_ a Selector set, then fallback
		to the Selector set of the Model.
	*/
	if len(index.DocMap["Stack"]) != 1 {
		return "", fmt.Errorf("simulation folder contains %d Stacks, expected 1", len(index.DocMap["Stack"]))
	}
	stackDoc := &index.DocMap["Stack"][0]
	stackSpec := stackDoc.Spec.(*schema_kind.StackSpec)
	if stackSpec.Models == nil {
		return "", fmt.Errorf("stack contains no models")
	}
	// For each model (instance) in this stack.
	for _, model := range *stackSpec.Models {
		if model.Name == "simbus" || model.Channels == nil {
			continue
		}
		// For each channel of this model.
	model_channel:
		for _, channel := range *model.Channels {
			if channel.Name == nil {
				continue
			}
			// Compare the sgDoc labels with the selectors of this channel.
			selectorChannel := channel
			if channel.Selectors == nil {
				if channel.Alias == nil || model.Model == nil {
					continue
				}
				slog.Info("  stack.model.channel missing selectors", "alias", *channel.Alias)
				// Search the channels on the Model Definition.
				for _, modelDfn := range index.DocMap["Model"] {
					if modelDfn.Metadata.Name != model.Model.Name {
						continue
					}
					modelDfnSpec := modelDfn.Spec.(*schema_kind.ModelSpec)
					if modelDfnSpec.Channels == nil {
						continue
					}
					for _, modelChn := range *modelDfnSpec.Channels {
						if modelChn.Alias == nil || *modelChn.Alias != *channel.Alias {
							continue
						}
						if channel.Selectors == nil {
							slog.Info("  model.channel missing selectors", "alias", *channel.Alias)
						}
						selectorChannel = modelChn
					}
				}
			}
			if selectorChannel.Selectors == nil {
				continue model_channel
			}
			// Each selector must match to a label.
			selectorMatchCount := 0
			for selector, selector_val := range *selectorChannel.Selectors {
				selectorFound := false
				for label, label_val := range sgDoc.Metadata.Labels {
					if selector != label {
						continue
					}
					selectorFound = true
					if selector_val != label_val {
						slog.Debug(fmt.Sprintf("  selector value mismatch: %v != %v (%s)", selector_val, label_val, label))
						continue model_channel
					}
					selectorMatchCount += 1
				}
				if !selectorFound {
					slog.Info("  selector not found", "label", selector)
				}
			}
			if selectorMatchCount == len(*selectorChannel.Selectors) {
				slog.Info("SimBus channel found", "name", *channel.Name, "alias", selectorChannel.Alias)
				return *channel.Name, nil
			}
		}
	}

	return "", fmt.Errorf("stack contains no Model:Channel with matching selectors")
}

func (c *GenModelCFmuAnnotationCommand) annotateSignalgroup(signalgroupDoc *kind.KindDoc) error {
	// Apply annotations.
	ruleset, err := c.getRuleset()
	if err != nil {
		return err
	}
	if len(ruleset.rules) > 0 {
		// Binary signals are not annotated by the rules.
		if signalgroupDoc.Metadata.Annotations["vector_type"] != "binary" {
			if err := c.applyRule(ruleset, signalgroupDoc); err != nil {
				return fmt.Errorf("could not apply rules. (%w)", err)
			}
		}

		simbusChannelName, err := lookupSimBusChannelName(c.index, signalgroupDoc)
		if err != nil {
			slog.Error("SignalGroup not associated with SimBus channel", "name", signalgroupDoc.Metadata.Name, "file", signalgroupDoc.File, "error", err)
		} else {
			if signalgroupDoc.Metadata.Labels == nil {
				signalgroupDoc.Metadata.Labels = schema_kind.Labels{}
			}
			signalgroupDoc.Metadata.Labels["virtual_model_name"] = virtualModelName
			signalgroupDoc.Metadata.Labels["virtual_channel_name"] = simbusChannelName
		}
	}

	return nil
}

// assignVariables sets the variable annotations (vref, type and name) of the
// signals with a causality, these are the single definition of each signal. The
// name is the signal name, with the channel appended if the signal is also a
// variable of another channel.
func (c *GenModelCFmuAnnotationCommand) assignVariables() {
	channels := map[string]string{} // Variable name -> channel which has it.
	for i, doc := range c.work.DocMap["SignalGroup"] {
		if !c.annotated[i] {
			continue
		}
		channel, _ := virtualChannel(doc)
		for _, signal := range doc.Spec.(*schema_kind.SignalGroupSpec).Signals {
			if signal.Annotations == nil || (*signal.Annotations)["internal"] == true {
				continue
			}
			if direction, ok := (*signal.Annotations)[fmiVariablePrefix+"causality"].(string); ok && (direction == "input" || direction == "output") {
				c.vref += 1
				(*signal.Annotations)[fmiVariablePrefix+"vref"] = c.vref
				(*signal.Annotations)[fmiVariablePrefix+"type"] = "Real"
				// The same signal on another channel is another variable.
				name := signal.Signal
				if first, ok := channels[name]; !ok {
					channels[name] = channel
				} else if first != channel {
					name = signal.Signal + "_" + channel
				}
				(*signal.Annotations)[fmiVariablePrefix+"name"] = name
			}
		}
	}
}

// writeMergedSignalGroups writes the SignalGroups which are annotated, merged
// per channel, to the simulation (one file of the non-binary and one file of the
// binary signals). These are the SignalGroups of the Virtual Model, the
// original SignalGroups are not changed.
func (c *GenModelCFmuAnnotationCommand) writeMergedSignalGroups(files []string) error {
	scalar, binary := mergedSignalGroups(c.work, c.signalGroups)
	if err := c.assignBinaryVrefs(binary); err != nil {
		return err
	}
	for i, groups := range [][]schema_kind.SignalGroup{scalar, binary} {
		file := files[i]
		if len(groups) == 0 {
			delete(c.index.FileMap, file)
			if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		fmt.Fprintf(flag.CommandLine.Output(), "Create merged SignalGroups: %s\n", file)
		for j := range groups {
			if err := writeYaml(&groups[j], file, j > 0); err != nil {
				return err
			}
		}
		if err := c.index.Add(file); err != nil {
			return err
		}
	}
	return nil
}

// The annotations of a binary signal which hold value references.
var (
	binaryVrefAnnotations     = []string{"fmi_variable_vref", "fmi_variable_vref_input", "fmi_variable_vref_output"}
	binaryVrefListAnnotations = []string{
		"dse.standards.fmi-ls-binary-to-text.vref",
		"dse.standards.fmi-ls-bus-topology.rx_vref",
		"dse.standards.fmi-ls-bus-topology.tx_vref",
	}
)

var busIdOfMimeType = regexp.MustCompile(`;\s*bus_id=(\d+)`)

// completeBinarySignal adds the annotations which a binary signal needs to be
// an FMU variable, and which are missing. The mime_type is mandatory. Without
// a complete rx_vref and tx_vref there is one input (rx) and one output (tx)
// variable, with temporary references which are replaced by assignBinaryVrefs.
// The text encoding (encoding and vref list) is only for FMI 2, which has the
// binary data in String variables.
func completeBinarySignal(signal schema_kind.Signal, fmi2 bool) error {
	if signal.Annotations == nil {
		return fmt.Errorf("binary signal %s has no annotation mime_type", signal.Signal)
	}
	annotations := *signal.Annotations
	mimeType, _ := annotations["mime_type"].(string)
	if mimeType == "" {
		return fmt.Errorf("binary signal %s has no annotation mime_type", signal.Signal)
	}

	const (
		busId    = "dse.standards.fmi-ls-bus-topology.bus_id"
		rxVref   = "dse.standards.fmi-ls-bus-topology.rx_vref"
		txVref   = "dse.standards.fmi-ls-bus-topology.tx_vref"
		textVref = "dse.standards.fmi-ls-binary-to-text.vref"
		encoding = "dse.standards.fmi-ls-binary-to-text.encoding"
		vref     = "fmi_variable_vref"
	)
	if _, ok := annotations[busId]; !ok {
		id := 1
		if m := busIdOfMimeType.FindStringSubmatch(mimeType); m != nil {
			id, _ = strconv.Atoi(m[1])
		}
		annotations[busId] = id
	}
	if _, ok := annotations[encoding]; fmi2 && !ok {
		annotations[encoding] = "ascii85"
	}
	rx, _ := annotations[rxVref].([]any)
	tx, _ := annotations[txVref].([]any)
	if len(rx) == 0 || len(tx) == 0 {
		rx, tx = []any{1}, []any{2}
		annotations[rxVref], annotations[txVref] = rx, tx
		delete(annotations, textVref)
		for _, k := range binaryVrefAnnotations {
			delete(annotations, k)
		}
	}
	if _, ok := annotations[vref]; !ok {
		annotations[vref] = rx[0]
	}
	if _, ok := annotations[textVref]; fmi2 && !ok {
		annotations[textVref] = slices.Concat(rx, tx)
	}
	return nil
}

// assignBinaryVrefs completes the annotations of the binary signals (see
// completeBinarySignal) and replaces their value references with the next
// unused references (after those of the scalar variables), so that they are
// unique in the FMU. The references of a signal keep their order, and a
// reference used by several annotations of the signal remains the same.
func (c *GenModelCFmuAnnotationCommand) assignBinaryVrefs(groups []schema_kind.SignalGroup) error {
	for _, group := range groups {
		for _, signal := range group.Spec.Signals {
			if err := completeBinarySignal(signal, c.fmiVersion == "2"); err != nil {
				return fmt.Errorf("%w (channel %s)", err, *group.Metadata.Name)
			}
			annotations := *signal.Annotations
			used := []int{}
			for _, k := range binaryVrefAnnotations {
				if v, ok := annotations[k].(int); ok {
					used = append(used, v)
				}
			}
			for _, k := range binaryVrefListAnnotations {
				if list, ok := annotations[k].([]any); ok {
					for _, item := range list {
						if v, ok := item.(int); ok {
							used = append(used, v)
						}
					}
				}
			}
			slices.Sort(used)
			mapping := map[int]int{}
			for _, v := range slices.Compact(used) {
				c.vref += 1
				mapping[v] = c.vref
			}
			for _, k := range binaryVrefAnnotations {
				if v, ok := annotations[k].(int); ok {
					annotations[k] = mapping[v]
				}
			}
			for _, k := range binaryVrefListAnnotations {
				if list, ok := annotations[k].([]any); ok {
					renumbered := slices.Clone(list)
					for i, item := range list {
						if v, ok := item.(int); ok {
							renumbered[i] = mapping[v]
						}
					}
					annotations[k] = renumbered
				}
			}
		}
	}
	return nil
}

// generatedFiles returns the files of the merged SignalGroups (non-binary,
// binary) of the simulation.
func (c *GenModelCFmuAnnotationCommand) generatedFiles() []string {
	files := []string{}
	for _, name := range mergedSignalGroupFiles {
		files = append(files, filepath.Join(c.simpath, "data", name))
	}
	return files
}

// checkGeneratedFiles checks that the files of the merged SignalGroups, which
// are replaced, are not files of the user.
func (c *GenModelCFmuAnnotationCommand) checkGeneratedFiles(files []string) error {
	for _, file := range files {
		if _, err := os.Stat(file); err != nil {
			continue
		}
		docs := 0
		for _, list := range c.index.DocMap {
			for _, doc := range list {
				if doc.File != file {
					continue
				}
				docs++
				if _, ok := doc.Metadata.Annotations[mergedSourcesAnnotation]; !ok || doc.Kind != "SignalGroup" {
					return fmt.Errorf("file %s exists and is not a generated SignalGroup file, not replaced", file)
				}
			}
		}
		if docs == 0 {
			return fmt.Errorf("file %s exists and is not a generated SignalGroup file, not replaced", file)
		}
	}
	return nil
}

func (c *GenModelCFmuAnnotationCommand) getRuleset() (ruleset Ruleset, err error) {
	if len(c.ruleFile) > 0 {
		ruleset.rules, err = operations.LoadCsv(c.ruleFile)
		if err != nil {
			err = fmt.Errorf("unable to load CSV: %s (%w)", c.ruleFile, err)
		}
	} else {
		switch c.ruleset {
		case "signal-direction":
			// As the dse.opstools merge: the direction annotations and their
			// aliases, softecu_direction has precedence (as the last rule applied).
			ruleset.rules = [][]string{{"Annotation", "Value", "FmiAnnotation", "FmiValue"}}
			for _, annotation := range []string{"direction", "softecu_direction"} {
				for value, causality := range map[string]string{
					"input": "input", "sourcetotarget": "input", "m2e": "input",
					"output": "output", "targettosource": "output", "e2m": "output",
				} {
					ruleset.rules = append(ruleset.rules, []string{annotation, value, fmiVariablePrefix + "causality", causality})
				}
			}
		case "":
			// Nothing to do ... no ruleset.
		default:
			err = fmt.Errorf("ruleset not supported: %s ", c.ruleset)
		}
	}
	return
}

func (c *GenModelCFmuAnnotationCommand) applyRule(ruleset Ruleset, signalgroupDoc *kind.KindDoc) error {
	signalgroupSpec := signalgroupDoc.Spec.(*schema_kind.SignalGroupSpec)

	for _, signal := range signalgroupSpec.Signals {
		if signal.Annotations == nil {
			continue
		}
		for _, rule := range ruleset.rules[1:] {
			if ann, ok := (*signal.Annotations)[rule[0]].(string); ok {
				if strings.EqualFold(ann, rule[1]) {
					(*signal.Annotations)[rule[2]] = rule[3]
				}
			}
		}
	}

	return nil
}
