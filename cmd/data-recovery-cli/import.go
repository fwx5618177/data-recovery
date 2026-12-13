package main

import "data-recovery/internal/importcli"

func importCommand(args []string) (any, error)       { return importcli.Import(args) }
func verifyImportCommand(args []string) (any, error) { return importcli.Verify(args) }
