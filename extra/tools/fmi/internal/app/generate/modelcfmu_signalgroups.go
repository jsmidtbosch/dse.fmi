// Copyright 2025 Robert Bosch GmbH
//
// SPDX-License-Identifier: Apache-2.0

package generate

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/boschglobal/dse.clib/extra/go/file/handler/kind"
	"github.com/boschglobal/dse.clib/extra/go/file/index"

	schema_kind "github.com/boschglobal/dse.schemas/code/go/dse/kind"
)

// virtualModelName is the Virtual Model of the ModelC FMU (see fmimodelc.h).
const virtualModelName = "__fmu_modelc_runtime__"

// The annotations which define the FMU variables of a ModelC FMU.
const fmiVariablePrefix = "fmi_variable_"

// The generated SignalGroups (merged per channel) of the non-binary and of the
// binary signals, in the data folder of the simulation.
var mergedSignalGroupFiles = []string{"signalgroup_scalar.yaml", "signalgroup_binary.yaml"}

// The annotation of a merged SignalGroup which lists (comma-separated) the
// names of the SignalGroups which it is merged from.
const mergedSourcesAnnotation = "modelcfmu_signalgroups"

// copySignalGroups returns an index of copies of the SignalGroups (except those
// of the files excluded), which can be annotated without changing the (saved)
// originals.
func copySignalGroups(idx *index.YamlFileIndex, exclude []string) *index.YamlFileIndex {
	work := index.NewYamlFileIndex()
	for _, doc := range idx.DocMap["SignalGroup"] {
		if slices.Contains(exclude, doc.File) {
			continue
		}
		spec := *doc.Spec.(*schema_kind.SignalGroupSpec)
		spec.Signals = slices.Clone(spec.Signals)
		for i, signal := range spec.Signals {
			if signal.Annotations != nil {
				annotations := maps.Clone(*signal.Annotations)
				spec.Signals[i].Annotations = &annotations
			}
		}
		doc.Spec = &spec
		doc.Metadata.Labels = maps.Clone(doc.Metadata.Labels)
		doc.Metadata.Annotations = maps.Clone(doc.Metadata.Annotations)
		work.DocMap["SignalGroup"] = append(work.DocMap["SignalGroup"], doc)
	}
	return work
}

// mergedSignalGroups returns the SignalGroups of the FMU: for each channel one
// SignalGroup of the scalar (non-binary) signals and one SignalGroup of the
// binary signals, in which a signal is defined once. Internal signals are
// ignored, and scalar signals which are not variables of this FMU (no
// causality) are removed. Only the SignalGroups in the filter (comma-separated
// names, default all) are used, a merged SignalGroup (see
// mergedSourcesAnnotation) by the names it is merged from, and only
// SignalGroups of the Virtual Model.
func mergedSignalGroups(idx *index.YamlFileIndex, filter string) (scalar, binary []schema_kind.SignalGroup) {
	names := []string{}
	if len(filter) > 0 {
		names = strings.Split(filter, ",")
	}
	type channelGroup struct {
		group   *schema_kind.SignalGroup
		seen    map[string]bool
		sources []string
	}
	channels := map[string]*channelGroup{}
	scalarGroups, binaryGroups := []*channelGroup{}, []*channelGroup{}
	for _, doc := range idx.DocMap["SignalGroup"] {
		sources := []string{doc.Metadata.Name}
		if v, ok := doc.Metadata.Annotations[mergedSourcesAnnotation].(string); ok {
			sources = strings.Split(v, ",")
		}
		if len(names) > 0 && !slices.ContainsFunc(sources, func(n string) bool { return slices.Contains(names, n) }) {
			continue
		}
		if _, ok := doc.Metadata.Labels["index"]; ok {
			continue
		}
		isBinary := doc.Metadata.Annotations["vector_type"] == "binary"
		// Only the SignalGroups of the Virtual Model.
		channel, ok := virtualChannel(doc)
		if !ok {
			continue
		}
		key := fmt.Sprintf("%t/%s", isBinary, channel)
		cg, ok := channels[key]
		if !ok {
			labels := schema_kind.Labels{}
			for _, k := range []string{"channel", "virtual_model_name", "virtual_channel_name"} {
				if v, ok := doc.Metadata.Labels[k]; ok {
					labels[k] = v
				}
			}
			cg = &channelGroup{
				group: &schema_kind.SignalGroup{
					Kind:     "SignalGroup",
					Metadata: &schema_kind.ObjectMetadata{Name: &channel, Labels: &labels, Annotations: &schema_kind.Annotations{}},
				},
				seen: map[string]bool{},
			}
			if isBinary {
				(*cg.group.Metadata.Annotations)["vector_type"] = "binary"
				binaryGroups = append(binaryGroups, cg)
			} else {
				scalarGroups = append(scalarGroups, cg)
			}
			channels[key] = cg
		}
		for _, source := range sources {
			if !slices.Contains(cg.sources, source) {
				cg.sources = append(cg.sources, source)
			}
		}
		for _, signal := range doc.Spec.(*schema_kind.SignalGroupSpec).Signals {
			if signal.Annotations != nil && (*signal.Annotations)["internal"] == true {
				continue
			}
			if !isBinary && (signal.Annotations == nil || (*signal.Annotations)[fmiVariablePrefix+"causality"] == nil) {
				continue
			}
			if cg.seen[signal.Signal] {
				continue
			}
			cg.seen[signal.Signal] = true
			cg.group.Spec.Signals = append(cg.group.Spec.Signals, signal)
		}
	}
	for _, cg := range slices.Concat(scalarGroups, binaryGroups) {
		(*cg.group.Metadata.Annotations)[mergedSourcesAnnotation] = strings.Join(cg.sources, ",")
	}
	for _, cg := range scalarGroups {
		if len(cg.group.Spec.Signals) > 0 {
			scalar = append(scalar, *cg.group)
		}
	}
	for _, cg := range binaryGroups {
		if len(cg.group.Spec.Signals) > 0 {
			binary = append(binary, *cg.group)
		}
	}
	return
}

// variableNames returns the SignalGroups with the signal names replaced by the
// names of the FMU variables (fmi_variable_name), these differ from the signal
// names for a signal which is a variable of several channels.
func variableNames(groups []schema_kind.SignalGroup) []schema_kind.SignalGroup {
	named := slices.Clone(groups)
	for i, group := range named {
		group.Spec.Signals = slices.Clone(group.Spec.Signals)
		for j, signal := range group.Spec.Signals {
			if signal.Annotations == nil {
				continue
			}
			if name, ok := (*signal.Annotations)[fmiVariablePrefix+"name"].(string); ok {
				group.Spec.Signals[j].Signal = name
			}
		}
		named[i] = group
	}
	return named
}

// fmiAnnotations returns the annotations of a signal which define the FMU
// variable(s) (as strings, to compare values of different YAML types).
func fmiAnnotations(signal schema_kind.Signal) map[string]string {
	annotations := map[string]string{}
	if signal.Annotations == nil {
		return annotations
	}
	for k, v := range *signal.Annotations {
		if strings.HasPrefix(k, fmiVariablePrefix) || strings.HasPrefix(k, "dse.standards.") {
			annotations[k] = fmt.Sprint(v)
		}
	}
	return annotations
}

// signalGroupPrecedence returns the indexes of the SignalGroups in the order in
// which they are parsed by the Virtual Model, i.e. by file (sorted, as in the
// model_runtime__yaml_files annotation) and then by position in the file.
func signalGroupPrecedence(idx *index.YamlFileIndex) []int {
	order := make([]int, len(idx.DocMap["SignalGroup"]))
	for i := range order {
		order[i] = i
	}
	docs := idx.DocMap["SignalGroup"]
	slices.SortStableFunc(order, func(a, b int) int {
		return strings.Compare(docs[a].File, docs[b].File)
	})
	return order
}

// virtualChannel returns the channel of a SignalGroup of the Virtual Model.
func virtualChannel(doc kind.KindDoc) (string, bool) {
	channel, ok := doc.Metadata.Labels["virtual_channel_name"]
	return channel, ok && doc.Metadata.Labels["virtual_model_name"] == virtualModelName
}

// resolveSharedSignals leaves a single annotated definition for a signal which
// is repeated in several (annotated) SignalGroups of a channel. A signal is a
// single FMU variable: if its definitions agree on the direction then the first
// definition is used and only that keeps its fmi_variable_* annotations.
// If the directions differ (an input and an output) then the signal is connected
// internally and is not a variable of the FMU, none of its definitions keep the
// annotations (as when merging SignalGroups with dse.opstools). Internal
// signals are ignored.
func resolveSharedSignals(idx *index.YamlFileIndex, annotated map[int]bool) {
	causality := fmiVariablePrefix + "causality"
	type definition struct {
		doc, signal int
		causality   any
	}
	definitions := map[string][]definition{}
	for _, i := range signalGroupPrecedence(idx) {
		doc := idx.DocMap["SignalGroup"][i]
		channel, ok := virtualChannel(doc)
		if !ok || !annotated[i] {
			continue
		}
		for j, signal := range doc.Spec.(*schema_kind.SignalGroupSpec).Signals {
			if signal.Annotations == nil || (*signal.Annotations)["internal"] == true {
				continue
			}
			c := (*signal.Annotations)[causality]
			if c != "input" && c != "output" {
				continue
			}
			key := channel + "/" + signal.Signal
			definitions[key] = append(definitions[key], definition{i, j, c})
		}
	}
	for _, defs := range definitions {
		conflict := slices.ContainsFunc(defs, func(d definition) bool { return d.causality != defs[0].causality })
		for _, d := range defs {
			if !conflict && d == defs[0] {
				continue
			}
			doc := &idx.DocMap["SignalGroup"][d.doc]
			signal := doc.Spec.(*schema_kind.SignalGroupSpec).Signals[d.signal]
			for k := range *signal.Annotations {
				if strings.HasPrefix(k, fmiVariablePrefix) {
					delete(*signal.Annotations, k)
					idx.Updated(doc.File)
				}
			}
		}
	}
}

// diffAnnotations returns the first annotation which differs between a and b.
func diffAnnotations(a, b map[string]string) (key string, av string, bv string, differs bool) {
	keys := slices.Sorted(maps.Keys(a))
	keys = append(keys, slices.Sorted(maps.Keys(b))...)
	slices.Sort(keys)
	for _, k := range slices.Compact(keys) {
		x, xOk := a[k]
		y, yOk := b[k]
		if xOk != yOk || x != y {
			return k, x, y, true
		}
	}
	return "", "", "", false
}

// validateSharedSignals checks a signal repeated in several SignalGroups of a
// channel. The Virtual Model uses one definition (the first, in parsing order)
// and the FMU Model Description is generated from the same SignalGroups, so:
//   - the dse.standards.* annotations must be the same in each definition,
//   - SignalGroups which define the FMU variable (fmi_variable_*) must
//     agree, and
//   - a definition of the FMU variable must not be hidden by an earlier
//     definition which doesn't have it.
//
// All SignalGroups visible to the Virtual Model are checked, not only those
// being exported or annotated. A hidden definition is only checked if hidden
// is set (it isn't a problem for SignalGroups which are merged).
func validateSharedSignals(idx *index.YamlFileIndex, hidden bool) error {
	type definition struct {
		group       string
		annotations map[string]string
	}
	causality := fmiVariablePrefix + "causality"
	first := map[string]definition{}    // First definition of a signal.
	variable := map[string]definition{} // First definition of the variable.
	for _, i := range signalGroupPrecedence(idx) {
		doc := idx.DocMap["SignalGroup"][i]
		channel, ok := virtualChannel(doc)
		if !ok {
			continue
		}
		for _, signal := range doc.Spec.(*schema_kind.SignalGroupSpec).Signals {
			// Internal signals are not part of the Virtual Model (as in ModelC).
			if signal.Annotations != nil && (*signal.Annotations)["internal"] == true {
				continue
			}
			key := channel + "/" + signal.Signal
			annotations := fmiAnnotations(signal)
			def := definition{doc.Metadata.Name, annotations}
			standards := func(a map[string]string) map[string]string {
				m := map[string]string{}
				for k, v := range a {
					if strings.HasPrefix(k, "dse.standards.") {
						m[k] = v
					}
				}
				return m
			}
			f, ok := first[key]
			if !ok {
				first[key] = def
			} else if k, a, b, differs := diffAnnotations(standards(f.annotations), standards(annotations)); differs {
				return fmt.Errorf("signal %s of channel %s is defined differently in SignalGroups %s and %s (%s: %q != %q)",
					signal.Signal, channel, f.group, doc.Metadata.Name, k, a, b)
			}
			if _, ok := annotations[causality]; !ok {
				continue
			}
			v, ok := variable[key]
			if !ok {
				variable[key] = def
				if f := first[key]; hidden && f.group != def.group {
					return fmt.Errorf("signal %s of channel %s is a variable in SignalGroup %s, but hidden by the earlier definition in SignalGroup %s",
						signal.Signal, channel, doc.Metadata.Name, f.group)
				}
			} else if k, a, b, differs := diffAnnotations(v.annotations, annotations); differs {
				return fmt.Errorf("signal %s of channel %s is defined differently in SignalGroups %s and %s (%s: %q != %q)",
					signal.Signal, channel, v.group, doc.Metadata.Name, k, a, b)
			}
		}
	}
	return nil
}
