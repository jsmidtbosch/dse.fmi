---
title: "Model - ModelC FMU"
linkTitle: "ModelC FMU"
tags:
- FMI
- ModelC
- ModelC FMU
- Workflow
- Model
github_repo: "https://github.com/boschglobal/dse.fmi"
github_subdir: "doc"
---

## Synposis

Generate an FMU which includes the ModelC Runtime and a complete simulation.

## Workflow

### Structure

```text
examples/direct
    └── sim
    │   ├── data
    │   │    └── simulation.yml
    │   │    └── direct_index.yml           <-- Workflow generated direct index (SignalGroup).
    │   └── model
    │       └── direct
    │           └── lib/libdirect.so
    │           └── data/model.yml
    └── fmu
        └── direct/                         <-- Packaged FMU layout (can be directly operated).
        └── direct.fmu                      <-- FMU archive file.
```

## Transformations

generate-fmimodelc
    gen-modelcfmu
    gen-modelcfmu-annotations

GenFmiModelcCommand (gen-modelcfmu)
    signalgroups
        Signal Groups to export as FMU variables
        default is all

GenFmuAnnotationCommand (gen-modelcfmu-annotations)
    fmi_variable_vref
    fmi_variable_type
    fmi_variable_name

GenModelCFmuCommand (gen-modelcfmu)
    The FMU variables (Model Description) are taken from the SignalGroups of
    the Virtual Model (labels virtual_model_name and virtual_channel_name).
    signalgroups
        Optional filter (SignalGroup names), only the variables of the
        SignalGroups which are merged from these (annotation
        modelcfmu_signalgroups) are exported. Default is all.

GenModelCFmuAnnotationCommand
    signalgroups **** needs to smart select all ****
        Only the SignalGroups passed (SignalGroup names) are used, default
        is all.

    The SignalGroups are not changed. The selected SignalGroups are merged
    per channel into new SignalGroups of the Virtual Model, written to the
    data folder of the simulation:
        data/signalgroup_scalar.yaml
        data/signalgroup_binary.yaml
    Each file has one SignalGroup (named by the channel) for each channel, its
    annotation modelcfmu_signalgroups lists the SignalGroups it is merged from.
    The files are replaced when the command is run again (a file which was
    not generated is never replaced, this is an error) and removed if there
    are no signals of that kind.

    Stack
        model_runtime__model_inst ... list of mi, set automatically
        model_runtime__yaml_files ... all yaml files (including the above)

    SignalGroup
        must contain metadata:name
        signal must contain direction
            fmi_variable_vref
            fmi_variable_type
            fmi_variable_name
        The name is the signal name, if the same signal is also a variable
        of another channel then the channel is appended (<signal>_<channel>)
        for the second variable.
        (binary signals are not annotated by the rules, but their value
        references (fmi_variable_vref*, and the vref, rx_vref and tx_vref lists
        of dse.standards.*) are replaced in the generated SignalGroup by the
        next unused references, after those of the scalar variables.)
        A binary signal must have the annotation mime_type (an error if
        missing). If missing, these are added: bus_id (from the bus_id of the
        mime_type, else 1), and, if there is no rx_vref and tx_vref, one input
        (rx) and one output (tx) variable, with fmi_variable_vref following.
        For FMI 2 (-fmiVersion, default 2) the encoding (ascii85) and the vref
        list of dse.standards.fmi-ls-binary-to-text are also added, which is
        not done for FMI 3.)

        A signal repeated in several SignalGroups of a channel is a single
        FMU variable, defined by the first definition. If the definitions
        have different directions (an input and an output) the signal is
        connected internally and is not an FMU variable (same as the
        dse.opstools merge), it is not part of the merged SignalGroups.
        Signals with the annotation internal: true are ignored.
        Differing dse.standards.* annotations are an error.

        Ruleset (-ruleset)
            signal-direction ... causality from the softecu_direction or
                direction annotation (as the dse.opstools merge: input,
                SourceToTarget, m2e / output, TargetToSource, e2m; not case
                sensitive; softecu_direction has precedence).

### Annotations

### Direct Index

### Patcher

### Generate FMU

## Simulation (DSE)

```md
--8<-- "user/models/modelcfmu/script.md"
```

### Example

```bash
task generate-modelcfmu FMU_NAME=foo
```

```md
--8<-- "user/models/modelcfmu/task.md"
```
