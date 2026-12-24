package engine

import (
	"context"
	"encoding/binary"
	"slices"
	"testing"
	"unicode/utf16"
)

// compiledMOF is what the DSC compiler writes: a module in each resource, in any order.
const compiledMOF = `/*
@TargetNode='NODE1'
*/
instance of cChocoInstaller as $r1
{
ResourceID = "[cChocoInstaller]I";
 ModuleName = "cChoco";
 SourceInfo = "::4::9::cChocoInstaller";
 ModuleVersion = "2.6.0.0";
};

instance of cChocoPackageInstall as $r2
{
ModuleVersion = "2.6.0.0";
 Names = {
    "git"
};
 ModuleName = "cChoco";
};

instance of MSFT_FileDirectoryConfiguration as $r3
{
 ModuleName = "PsDesiredStateConfiguration";
ModuleVersion = "1.0";
};

instance of xWeb as $r4
{
 ModuleName = "xWebAdministration";
 ModuleVersion = "3.3.0";
};

instance of OMI_ConfigurationDocument
{
 Version="2.0.0";
};
`

func utf16LE(s string) []byte {
	out := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune(s)) {
		out = binary.LittleEndian.AppendUint16(out, u)
	}
	return out
}

// TestRunInstallsModules: the modules of a compiled MOF, in UTF-8 or UTF-16, are installed
// before the apply: each once, without the one of Windows and those already there.
func TestRunInstallsModules(t *testing.T) {
	for name, mof := range map[string][]byte{"utf-8": []byte(compiledMOF), "utf-16": utf16LE(compiledMOF)} {
		for _, c := range []struct {
			present   []string
			overwrite bool
			want      []string
		}{
			{nil, false, []string{"cChoco 2.6.0.0", "xWebAdministration 3.3.0"}},
			{[]string{"cChoco 2.6.0.0", "xWebAdministration 3.2.0"}, false, []string{"xWebAdministration 3.3.0"}},
			{[]string{"cChoco 2.6.0.0"}, true, []string{"cChoco 2.6.0.0", "xWebAdministration 3.3.0"}},
		} {
			e, script, _ := newTestEngine(t, &fakePuller{action: testActionApply(), mof: mof, moduleZip: []byte("PK")})
			mods := &fakeModules{present: c.present}
			e.Modules, e.Config.Policy.AllowModuleOverwrite = mods, c.overwrite
			if err := e.Run(context.Background()); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			var got []string
			for _, m := range mods.installed {
				got = append(got, m.Name+" "+m.Version)
			}
			if !slices.Equal(got, c.want) || script.applyCount != 1 {
				t.Errorf("%s, present %q: installed %q, want %q (applies: %d)", name, c.present, got, c.want, script.applyCount)
			}
		}
	}
}
