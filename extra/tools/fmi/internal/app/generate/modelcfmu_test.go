// Copyright 2025 Robert Bosch GmbH
//
// SPDX-License-Identifier: Apache-2.0

package generate

import (
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/boschglobal/dse.clib/extra/go/file/index"

	schema_kind "github.com/boschglobal/dse.schemas/code/go/dse/kind"

	"github.com/boschglobal/dse.fmi/extra/tools/fmi/pkg/fmi/fmi2"
	"github.com/boschglobal/dse.fmi/extra/tools/fmi/pkg/fmi/fmi3"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestGenModelCFmuAnnotationSignals_Sim(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	original, err := os.ReadFile(path.Join(simPath, "data/model.yaml"))
	require.NoError(t, err)

	require.NoError(t, annotateSharedSignals(simPath, "scalar_vector"))

	// The original SignalGroups are not changed.
	after, err := os.ReadFile(path.Join(simPath, "data/model.yaml"))
	require.NoError(t, err)
	assert.Equal(t, string(original), string(after))

	// The SignalGroup of the Virtual Model, one per channel.
	idx := index.NewYamlFileIndex()
	require.NoError(t, idx.Add(path.Join(simPath, mergedDataFile(0))))
	require.Len(t, idx.DocMap["SignalGroup"], 1)
	doc := idx.DocMap["SignalGroup"][0]
	assert.Equal(t, "scalar", doc.Metadata.Name)
	assert.Equal(t, "__fmu_modelc_runtime__", doc.Metadata.Labels["virtual_model_name"])
	assert.Equal(t, "scalar", doc.Metadata.Labels["virtual_channel_name"])
	signals := doc.Spec.(*schema_kind.SignalGroupSpec).Signals
	require.Len(t, signals, 2)
	for i, expected := range []struct {
		signal, causality string
		vref              int
	}{{"counter", "output", 1}, {"foo", "input", 2}} {
		assert.Equal(t, expected.signal, signals[i].Signal)
		assert.Equal(t, expected.causality, (*signals[i].Annotations)["fmi_variable_causality"])
		assert.Equal(t, expected.vref, (*signals[i].Annotations)["fmi_variable_vref"])
		assert.Equal(t, "Real", (*signals[i].Annotations)["fmi_variable_type"])
		assert.Equal(t, expected.signal, (*signals[i].Annotations)["fmi_variable_name"])
	}
	assert.Equal(t, 42, (*signals[1].Annotations)["fmi_variable_start_value"])

	// Stack annotations.
	var stackYaml schema_kind.Stack
	data, _ := os.ReadFile(path.Join(simPath, "data/simulation.yaml"))
	require.NoError(t, yaml.Unmarshal(data, &stackYaml))
	yamlFiles := []interface{}{
		"data/model.yaml",
		"data/runnable.yaml",
		"data/signalgroup-network.yaml",
		"data/signalgroup-signal.yaml",
		"data/signalgroup_scalar.yaml",
		"data/simulation.yaml",
	}
	assert.Equal(t, yamlFiles, (*stackYaml.Metadata.Annotations)["model_runtime__yaml_files"].([]interface{}))
	assert.Equal(t, "target_inst", (*stackYaml.Metadata.Annotations)["model_runtime__model_inst"])
}

func TestGenModelCFmuAnnotationLabels(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	stackPath := path.Join(simPath, "data/simulation.yaml")
	stack, err := os.ReadFile(stackPath)
	require.NoError(t, err)
	stack = []byte(strings.Replace(string(stack), "    - name: target_inst", `    - name: no_channels
      uid: 1
    - name: incomplete_channels
      uid: 2
      channels:
        - name: missing_alias
        - alias: missing_name
    - name: target_inst`, 1))
	require.NoError(t, os.WriteFile(stackPath, stack, 0600))

	cmd := NewGenModelCFmuAnnotationCommand("test")
	require.NoError(t, cmd.Parse([]string{"-sim", simPath, "-signalgroups", "scalar_vector,network"}))
	require.NoError(t, cmd.Run())

	idx := index.NewYamlFileIndex()
	idx.Scan(path.Join(simPath, "data"))
	for _, doc := range idx.DocMap["SignalGroup"] {
		assert.NotContains(t, doc.Metadata.Labels, "virtual_model_name")
		assert.NotContains(t, doc.Metadata.Labels, "virtual_channel_name")
	}

	// Repeated runs replace the generated SignalGroups.
	for range 2 {
		require.NoError(t, annotateSharedSignals(simPath, "scalar_vector"))
	}
	idx = index.NewYamlFileIndex()
	idx.Scan(path.Join(simPath, "data"))
	assert.Len(t, idx.DocMap["SignalGroup"], 4)
	for _, doc := range idx.DocMap["SignalGroup"] {
		switch doc.Metadata.Name {
		case "scalar":
			assert.Equal(t, "__fmu_modelc_runtime__", doc.Metadata.Labels["virtual_model_name"])
			assert.Equal(t, "scalar", doc.Metadata.Labels["virtual_channel_name"])
		case "scalar_vector", "network", "signal":
			assert.NotContains(t, doc.Metadata.Labels, "virtual_model_name")
			assert.NotContains(t, doc.Metadata.Labels, "virtual_channel_name")
		default:
			t.Fatalf("unexpected SignalGroup: %s", doc.Metadata.Name)
		}
	}
}

func TestScalarSignal_DuplicateSignalNames(t *testing.T) {
	signal := func(name string, vref int) schema_kind.Signal {
		return schema_kind.Signal{
			Signal: name,
			Annotations: &schema_kind.Annotations{
				"fmi_variable_causality": "output",
				"fmi_variable_vref":      vref,
			},
		}
	}
	sg1 := schema_kind.SignalGroupSpec{Signals: []schema_kind.Signal{signal("a", 10), signal("b", 11)}}
	sg2 := schema_kind.SignalGroupSpec{Signals: []schema_kind.Signal{signal("b", 11), signal("c", 12), signal("c", 12)}}

	fmu2 := fmi2.ModelDescription{}
	require.NoError(t, fmi2.ScalarSignal(&fmu2, sg1))
	require.NoError(t, fmi2.ScalarSignal(&fmu2, sg2))
	names2 := []string{}
	for _, v := range fmu2.ModelVariables.ScalarVariable {
		names2 = append(names2, v.Name)
	}
	assert.Equal(t, []string{"a", "b", "c"}, names2)
	// ModelStructure refers to the position of a variable, not its valueReference.
	indexes := []string{}
	for _, u := range fmu2.ModelStructure.Outputs.Unknown {
		indexes = append(indexes, u.Index)
	}
	assert.Equal(t, []string{"1", "2", "3"}, indexes)

	fmu3 := fmi3.ModelDescription{}
	require.NoError(t, fmi3.ScalarSignal(sg1, &fmu3))
	require.NoError(t, fmi3.ScalarSignal(sg2, &fmu3))
	names3 := []string{}
	for _, v := range *fmu3.ModelVariables.Float64 {
		names3 = append(names3, v.Name)
	}
	assert.Equal(t, []string{"a", "b", "c"}, names3)
}

func TestGenModelCFmuAnnotationSharedVref_SingleDefinition(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	// Additional SignalGroups of the same channel, repeating the signal y.
	sgYaml := func(signals ...string) []byte {
		doc := "---\nkind: SignalGroup\nmetadata:\n  name: scalar_vector\n  labels:\n    side: scalar_vector\nspec:\n  signals:\n"
		for _, name := range signals {
			doc += "    - signal: " + name + "\n      annotations:\n        direction: input\n"
		}
		return []byte(doc)
	}
	require.NoError(t, os.WriteFile(path.Join(simPath, "data/sg_a.yaml"), sgYaml("x", "y"), 0600))
	require.NoError(t, os.WriteFile(path.Join(simPath, "data/sg_b.yaml"), sgYaml("y", "z"), 0600))

	cmd := NewGenModelCFmuAnnotationCommand("test")
	require.NoError(t, cmd.Parse([]string{"-sim", simPath, "-signalgroups", "scalar_vector", "-ruleset", "signal-direction"}))
	require.NoError(t, cmd.Run())

	// A repeated signal is a single FMU variable, defined once.
	signals := readMergedSignals(t, simPath)
	vrefs := []any{}
	for _, name := range []string{"x", "y", "z"} {
		require.Contains(t, signals, name)
		vrefs = append(vrefs, signals[name]["fmi_variable_vref"])
	}
	assert.Len(t, slices.Compact(slices.Clone(vrefs)), 3)
	assert.NotContains(t, vrefs, nil)
}

// writeSharedSignalGroups writes SignalGroups (name -> signal annotations, the
// file names set the parsing order) which all define a signal "y" on a channel.
func writeSharedSignalGroups(t *testing.T, simPath string, groups map[string]string) {
	for name, annotations := range groups {
		sg := "---\nkind: SignalGroup\nmetadata:\n  name: " + name + "\n  labels:\n    side: scalar_vector\nspec:\n  signals:\n    - signal: y\n" + annotations
		require.NoError(t, os.WriteFile(path.Join(simPath, "data", name+".yaml"), []byte(sg), 0600))
	}
}

// mergedDataFile is the generated file (0: non-binary, 1: binary) in the data folder.
func mergedDataFile(i int) string {
	return path.Join("data", mergedSignalGroupFiles[i])
}

// readMergedSignals returns the annotations of the signals of the generated
// SignalGroups of the non-binary signals (none if there is no such file).
func readMergedSignals(t *testing.T, simPath string) map[string]schema_kind.Annotations {
	result := map[string]schema_kind.Annotations{}
	file := path.Join(simPath, mergedDataFile(0))
	if _, err := os.Stat(file); err != nil {
		return result
	}
	idx := index.NewYamlFileIndex()
	require.NoError(t, idx.Add(file))
	for _, doc := range idx.DocMap["SignalGroup"] {
		for _, signal := range doc.Spec.(*schema_kind.SignalGroupSpec).Signals {
			result[signal.Signal] = *signal.Annotations
		}
	}
	return result
}

func annotateSharedSignals(simPath string, groups string) error {
	cmd := NewGenModelCFmuAnnotationCommand("test")
	if err := cmd.Parse([]string{"-sim", simPath, "-signalgroups", groups, "-ruleset", "signal-direction"}); err != nil {
		return err
	}
	return cmd.Run()
}

func TestGenModelCFmuAnnotationSharedSignals_ConflictingDirections(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	// A signal repeated in a channel as an output and an input is connected
	// internally, it is not a variable of the FMU (as when merging SignalGroups).
	writeSharedSignalGroups(t, simPath, map[string]string{
		"sg_a": "      annotations:\n        direction: output\n",
		"sg_b": "      annotations:\n        direction: input\n",
		"sg_c": "",
	})
	require.NoError(t, annotateSharedSignals(simPath, "sg_a,sg_b,sg_c"))
	assert.NotContains(t, readMergedSignals(t, simPath), "y")
}

func TestGenModelCFmuAnnotationSharedSignals_InternalIgnored(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	// An internal signal doesn't take part in the merge, the other is kept.
	writeSharedSignalGroups(t, simPath, map[string]string{
		"sg_a": "      annotations:\n        direction: output\n        internal: true\n",
		"sg_b": "      annotations:\n        direction: input\n",
	})
	require.NoError(t, annotateSharedSignals(simPath, "sg_a,sg_b"))

	y := readMergedSignals(t, simPath)["y"]
	assert.Equal(t, "input", y["fmi_variable_causality"])
	assert.Equal(t, 1, y["fmi_variable_vref"])
}

func TestGenModelCFmuAnnotationSharedSignals_InputOnly(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	writeSharedSignalGroups(t, simPath, map[string]string{
		"sg_a": "      annotations:\n        direction: input\n",
		"sg_b": "      annotations:\n        direction: input\n",
	})
	require.NoError(t, annotateSharedSignals(simPath, "sg_a,sg_b"))

	// A single variable.
	assert.Equal(t, "input", readMergedSignals(t, simPath)["y"]["fmi_variable_causality"])
}

func TestGenModelCFmuAnnotationMergedSignalGroups(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	writeSharedSignalGroups(t, simPath, map[string]string{
		"sg_a": "      annotations:\n        direction: input\n",
		"sg_b": "      annotations:\n        direction: output\n",
	})
	require.NoError(t, annotateSharedSignals(simPath, "scalar_vector,network,sg_a,sg_b"))

	// One file of the non-binary and one file of the binary signals.
	idx := index.NewYamlFileIndex()
	idx.Scan(simPath)
	scalar, binary := mergedSignalGroups(idx, "")
	require.Len(t, scalar, 1)
	assert.Equal(t, "scalar", *scalar[0].Metadata.Name)
	names := []string{}
	for _, s := range scalar[0].Spec.Signals {
		names = append(names, s.Signal)
	}
	assert.Equal(t, []string{"counter", "foo"}, names) // y is internal
	require.Len(t, binary, 1)
	assert.Equal(t, "binary", (*binary[0].Metadata.Annotations)["vector_type"])
	assert.Equal(t, "network", (*binary[0].Metadata.Labels)["virtual_channel_name"])
	assert.FileExists(t, path.Join(simPath, mergedDataFile(1)))

	// The model description is built from the same SignalGroups.
	fmuXml := fmi2.ModelDescription{}
	_, err := fmi2.VariablesFromSignalGroupObject(&fmuXml, slices.Concat(scalar, binary))
	require.NoError(t, err)
	vrefs := map[string]string{}
	for _, v := range fmuXml.ModelVariables.ScalarVariable {
		vrefs[v.Name] = v.ValueReference
	}
	assert.NotContains(t, vrefs, "y")
	assert.Equal(t, "1", vrefs["counter"])

	fmuXml3 := fmi3.ModelDescription{}
	_, err = fmi3.VariablesFromSignalGroupObject(&fmuXml3, scalar)
	require.NoError(t, err)
	require.NotNil(t, fmuXml3.ModelVariables.Float64)
	assert.Len(t, *fmuXml3.ModelVariables.Float64, 2)
}

func TestGenModelCFmuAnnotationSignalGroupsFilter(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	writeSharedSignalGroups(t, simPath, map[string]string{
		"sg_a": "      annotations:\n        direction: input\n",
	})

	// Only the passed SignalGroups are merged (scalar_vector has counter and foo).
	require.NoError(t, annotateSharedSignals(simPath, "sg_a"))
	signals := readMergedSignals(t, simPath)
	assert.Contains(t, signals, "y")
	assert.NotContains(t, signals, "counter")

	// The same selection is possible when generating the FMU.
	require.NoError(t, annotateSharedSignals(simPath, "scalar_vector,sg_a"))
	idx := index.NewYamlFileIndex()
	idx.Scan(simPath)
	scalar, _ := mergedSignalGroups(idx, "sg_a")
	require.Len(t, scalar, 1)
	assert.Equal(t, "scalar_vector,sg_a", (*scalar[0].Metadata.Annotations)["modelcfmu_signalgroups"])
	scalar, _ = mergedSignalGroups(idx, "other")
	assert.Empty(t, scalar)
}

func TestGenModelCFmuAnnotationSharedSignals_OpstoolsDirections(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	// The aliases of the direction (not case sensitive) and softecu_direction
	// (which has precedence) are those of the dse.opstools merge.
	writeSharedSignalGroups(t, simPath, map[string]string{
		"sg_a": "      annotations:\n        direction: SourceToTarget\n",
		"sg_b": "      annotations:\n        direction: output\n        softecu_direction: m2e\n",
	})
	require.NoError(t, annotateSharedSignals(simPath, "sg_a,sg_b"))
	assert.Equal(t, "input", readMergedSignals(t, simPath)["y"]["fmi_variable_causality"])

	// An FMI causality (e.g. of an MCL) is compared as any other direction.
	writeSharedSignalGroups(t, simPath, map[string]string{
		"sg_a": "      annotations:\n        direction: input\n",
		"sg_b": "      annotations:\n        fmi_variable_causality: output\n",
	})
	require.NoError(t, annotateSharedSignals(simPath, "sg_a,sg_b"))
	assert.NotContains(t, readMergedSignals(t, simPath), "y")

	writeSharedSignalGroups(t, simPath, map[string]string{
		"sg_a": "      annotations:\n        direction: TargetToSource\n",
		"sg_b": "      annotations:\n        softecu_direction: e2m\n",
	})
	require.NoError(t, annotateSharedSignals(simPath, "sg_a,sg_b"))
	assert.Equal(t, "output", readMergedSignals(t, simPath)["y"]["fmi_variable_causality"])
}

func TestGenModelCFmuAnnotationGeneratedFiles(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))

	// A file which is not generated is not replaced.
	userFile := path.Join(simPath, mergedDataFile(1))
	require.NoError(t, os.WriteFile(userFile, []byte("---\nkind: SignalGroup\nmetadata:\n  name: mine\nspec:\n  signals: []\n"), 0600))
	require.ErrorContains(t, annotateSharedSignals(simPath, "scalar_vector,network"), "is not a generated SignalGroup file")
	data, err := os.ReadFile(userFile)
	require.NoError(t, err)
	assert.Contains(t, string(data), "name: mine")
	assert.NoFileExists(t, path.Join(simPath, mergedDataFile(0)))

	// A generated file which is no longer needed is removed.
	require.NoError(t, os.Remove(userFile))
	require.NoError(t, annotateSharedSignals(simPath, "scalar_vector,network"))
	assert.FileExists(t, path.Join(simPath, mergedDataFile(1)))
	require.NoError(t, annotateSharedSignals(simPath, "scalar_vector"))
	assert.FileExists(t, path.Join(simPath, mergedDataFile(0)))
	assert.NoFileExists(t, path.Join(simPath, mergedDataFile(1)))
}

func TestGenModelCFmuFmi3TimeVariable(t *testing.T) {
	cmd := NewModelCFmuCommand("test")
	xml, ok := cmd.createFmuXml("n", "u", "1", nil).(fmi2.ModelDescription)
	require.True(t, ok)
	assert.Empty(t, xml.ModelVariables.ScalarVariable)
	assert.Empty(t, xml.DefaultExperiment.StopTime)

	cmd.fmiVersion = "3"
	xml3, ok := cmd.createFmuXml("n", "u", "1", nil).(fmi3.ModelDescription)
	require.True(t, ok)
	assert.Empty(t, xml3.DefaultExperiment.StopTime)
	require.NotNil(t, xml3.ModelVariables.Float64)
	assert.Equal(t, "time", (*xml3.ModelVariables.Float64)[0].Name)
}

func TestGenModelCFmuAnnotationBinaryVrefs(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	original, err := os.ReadFile(path.Join(simPath, "data/signalgroup-network.yaml"))
	require.NoError(t, err)

	require.NoError(t, annotateSharedSignals(simPath, "scalar_vector,network"))

	// The vrefs of the binary signal (2..9 and 4, 5) follow those of the scalars
	// (1, 2) in the generated SignalGroup, the original is not changed.
	idx := index.NewYamlFileIndex()
	require.NoError(t, idx.Add(path.Join(simPath, mergedDataFile(1))))
	require.Len(t, idx.DocMap["SignalGroup"], 1)
	signal := idx.DocMap["SignalGroup"][0].Spec.(*schema_kind.SignalGroupSpec).Signals[0]
	annotations := *signal.Annotations
	assert.Equal(t, 5, annotations["fmi_variable_vref"])
	assert.Equal(t, 5, annotations["fmi_variable_vref_input"])
	assert.Equal(t, 6, annotations["fmi_variable_vref_output"])
	assert.Equal(t, []any{3, 4, 5, 6, 7, 8, 9, 10}, annotations["dse.standards.fmi-ls-binary-to-text.vref"])
	assert.Equal(t, []any{3, 5, 7, 9}, annotations["dse.standards.fmi-ls-bus-topology.rx_vref"])
	assert.Equal(t, []any{4, 6, 8, 10}, annotations["dse.standards.fmi-ls-bus-topology.tx_vref"])
	after, err := os.ReadFile(path.Join(simPath, "data/signalgroup-network.yaml"))
	require.NoError(t, err)
	assert.Equal(t, string(original), string(after))

	// All the variables of the FMU have a unique vref.
	scalar, binary := mergedSignalGroups(idxScan(simPath), "")
	fmuXml := fmi2.ModelDescription{}
	_, err = fmi2.VariablesFromSignalGroupObject(&fmuXml, slices.Concat(scalar, binary))
	require.NoError(t, err)
	vrefs := map[string]bool{}
	for _, v := range fmuXml.ModelVariables.ScalarVariable {
		assert.False(t, vrefs[v.ValueReference], "duplicate vref %s (%s)", v.ValueReference, v.Name)
		vrefs[v.ValueReference] = true
	}
	assert.Len(t, vrefs, 2+8)
}

func writeBinarySignalGroup(t *testing.T, simPath string, annotations string) {
	sg := "---\nkind: SignalGroup\nmetadata:\n  name: network\n  labels:\n    channel: network_vector\n  annotations:\n    vector_type: binary\nspec:\n  signals:\n    - signal: can\n" + annotations
	require.NoError(t, os.WriteFile(path.Join(simPath, "data/signalgroup-network.yaml"), []byte(sg), 0600))
}

func TestGenModelCFmuAnnotationBinaryDefaults(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))

	// Only the mime_type is mandatory.
	writeBinarySignalGroup(t, simPath, "      annotations:\n        mime_type: 'application/x-automotive-bus; interface=stream; type=frame; bus=can; schema=fbs; bus_id=3; node_id=2; interface_id=0'\n")
	require.NoError(t, annotateSharedSignals(simPath, "scalar_vector,network"))

	// One input and one output variable, after the 2 scalar variables.
	idx := index.NewYamlFileIndex()
	require.NoError(t, idx.Add(path.Join(simPath, mergedDataFile(1))))
	annotations := *idx.DocMap["SignalGroup"][0].Spec.(*schema_kind.SignalGroupSpec).Signals[0].Annotations
	assert.Equal(t, 3, annotations["fmi_variable_vref"])
	assert.Equal(t, []any{3, 4}, annotations["dse.standards.fmi-ls-binary-to-text.vref"])
	assert.Equal(t, []any{3}, annotations["dse.standards.fmi-ls-bus-topology.rx_vref"])
	assert.Equal(t, []any{4}, annotations["dse.standards.fmi-ls-bus-topology.tx_vref"])
	assert.Equal(t, 3, annotations["dse.standards.fmi-ls-bus-topology.bus_id"])
	assert.Equal(t, "ascii85", annotations["dse.standards.fmi-ls-binary-to-text.encoding"])

	scalar, binary := mergedSignalGroups(idxScan(simPath), "")
	fmuXml := fmi2.ModelDescription{}
	_, err := fmi2.VariablesFromSignalGroupObject(&fmuXml, slices.Concat(scalar, binary))
	require.NoError(t, err)
	names := []string{}
	for _, v := range fmuXml.ModelVariables.ScalarVariable {
		names = append(names, v.Name)
	}
	assert.Contains(t, names, "network_3_1_rx")
	assert.Contains(t, names, "network_3_1_tx")

	// The text encoding is only for FMI 2, the FMU is generated without it.
	cmd := NewGenModelCFmuAnnotationCommand("test")
	require.NoError(t, cmd.Parse([]string{"-sim", simPath, "-signalgroups", "scalar_vector,network", "-ruleset", "signal-direction", "-fmiVersion", "3"}))
	require.NoError(t, cmd.Run())
	idx = index.NewYamlFileIndex()
	require.NoError(t, idx.Add(path.Join(simPath, mergedDataFile(1))))
	annotations = *idx.DocMap["SignalGroup"][0].Spec.(*schema_kind.SignalGroupSpec).Signals[0].Annotations
	assert.NotContains(t, annotations, "dse.standards.fmi-ls-binary-to-text.encoding")
	assert.NotContains(t, annotations, "dse.standards.fmi-ls-binary-to-text.vref")
	assert.Equal(t, []any{3}, annotations["dse.standards.fmi-ls-bus-topology.rx_vref"])
	scalar, binary = mergedSignalGroups(idxScan(simPath), "")
	fmuXml3 := fmi3.ModelDescription{}
	_, err = fmi3.VariablesFromSignalGroupObject(&fmuXml3, slices.Concat(scalar, binary))
	require.NoError(t, err)
	require.NotNil(t, fmuXml3.ModelVariables.Binary)
	assert.Len(t, *fmuXml3.ModelVariables.Binary, 2)

	// Without the mime_type.
	writeBinarySignalGroup(t, simPath, "      annotations:\n        dse.standards.fmi-ls-bus-topology.bus_id: 1\n")
	require.ErrorContains(t, annotateSharedSignals(simPath, "scalar_vector,network"), "binary signal can has no annotation mime_type")

	// A partial rx/tx pair is replaced, with no stale input/output references.
	writeBinarySignalGroup(t, simPath, "      annotations:\n        mime_type: 'application/x-automotive-bus; bus_id=1'\n        dse.standards.fmi-ls-bus-topology.rx_vref: [7]\n        fmi_variable_vref_input: 7\n")
	require.NoError(t, annotateSharedSignals(simPath, "scalar_vector,network"))
	idx = index.NewYamlFileIndex()
	require.NoError(t, idx.Add(path.Join(simPath, mergedDataFile(1))))
	annotations = *idx.DocMap["SignalGroup"][0].Spec.(*schema_kind.SignalGroupSpec).Signals[0].Annotations
	assert.Equal(t, []any{3}, annotations["dse.standards.fmi-ls-bus-topology.rx_vref"])
	assert.Equal(t, []any{4}, annotations["dse.standards.fmi-ls-bus-topology.tx_vref"])
	assert.NotContains(t, annotations, "fmi_variable_vref_input")

	// Only FMI 2 and 3 are supported.
	cmd = NewGenModelCFmuAnnotationCommand("test")
	require.NoError(t, cmd.Parse([]string{"-sim", simPath, "-fmiVersion", "4"}))
	require.ErrorContains(t, cmd.Run(), "unsupported FMI version")
}

func idxScan(simPath string) *index.YamlFileIndex {
	idx := index.NewYamlFileIndex()
	idx.Scan(simPath)
	return idx
}

func TestGenModelCFmuAnnotationSignalOnSeveralChannels(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	// A second channel of the Target model.
	replaceInFile(t, path.Join(simPath, "data/simulation.yaml"), "          alias: scalar_vector\n",
		"          alias: scalar_vector\n        - name: scalar2\n          alias: scalar2_vector\n")
	replaceInFile(t, path.Join(simPath, "data/model.yaml"), "    - alias: network_vector\n",
		"    - alias: scalar2_vector\n      selectors:\n        side: scalar2_vector\n    - alias: network_vector\n")
	sg := "---\nkind: SignalGroup\nmetadata:\n  name: sg_c\n  labels:\n    side: scalar2_vector\nspec:\n  signals:\n    - signal: counter\n      annotations:\n        direction: output\n"
	require.NoError(t, os.WriteFile(path.Join(simPath, "data/sg_c.yaml"), []byte(sg), 0600))

	require.NoError(t, annotateSharedSignals(simPath, "scalar_vector,sg_c"))

	// The signal is a variable of both channels, the variables have different names.
	scalar, _ := mergedSignalGroups(idxScan(simPath), "")
	require.Len(t, scalar, 2)
	assert.Equal(t, "counter", (*scalar[0].Spec.Signals[0].Annotations)["fmi_variable_name"])
	assert.Equal(t, "counter", scalar[1].Spec.Signals[0].Signal)
	assert.Equal(t, "counter_scalar2", (*scalar[1].Spec.Signals[0].Annotations)["fmi_variable_name"])

	fmuXml := fmi2.ModelDescription{}
	_, err := fmi2.VariablesFromSignalGroupObject(&fmuXml, variableNames(scalar))
	require.NoError(t, err)
	names := []string{}
	for _, v := range fmuXml.ModelVariables.ScalarVariable {
		names = append(names, v.Name)
	}
	assert.Equal(t, []string{"counter", "foo", "counter_scalar2"}, names)
}

func replaceInFile(t *testing.T, file string, old string, new string) {
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Contains(t, string(data), old)
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(string(data), old, new, 1)), 0600))
}

func TestGenModelCFmuAnnotationConflictingSignals_Visible(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	// A different definition of an annotation which isn't a direction.
	annotated := "      annotations:\n        direction: input\n        dse.standards.x: a\n"
	writeSharedSignalGroups(t, simPath, map[string]string{
		"sg_a": annotated,
		"sg_b": strings.Replace(annotated, ": a", ": b", 1),
	})
	require.ErrorContains(t, annotateSharedSignals(simPath, "sg_a,sg_b"), "signal y of channel scalar is defined differently in SignalGroups sg_a and sg_b")
}

func TestGenModelCFmuHiddenVariable(t *testing.T) {
	simPath := path.Join(t.TempDir(), "sim")
	require.NoError(t, os.CopyFS(simPath, os.DirFS("../../../test/testdata/modelcfmu/sim")))
	// SignalGroups of the Virtual Model (e.g. annotated by hand): the first
	// definition is used, a variable which follows it would not be seen.
	for name, annotations := range map[string]string{"sg_a": "", "sg_b": "      annotations:\n        fmi_variable_causality: output\n"} {
		sg := "---\nkind: SignalGroup\nmetadata:\n  name: " + name + "\n  labels:\n    virtual_model_name: __fmu_modelc_runtime__\n    virtual_channel_name: scalar\nspec:\n  signals:\n    - signal: y\n" + annotations
		require.NoError(t, os.WriteFile(path.Join(simPath, "data", name+".yaml"), []byte(sg), 0600))
	}
	idx := index.NewYamlFileIndex()
	idx.Scan(simPath)
	require.ErrorContains(t, validateSharedSignals(idx, true), "hidden by the earlier definition in SignalGroup sg_a")
	require.NoError(t, validateSharedSignals(idx, false))
}
