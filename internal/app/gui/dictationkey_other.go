//go:build !darwin || ios

package gui

func watchDictationKey(*model) func() { return func() {} }

func ownFnKey(*model) func() { return func() {} }

func putBackFnAction() {}
