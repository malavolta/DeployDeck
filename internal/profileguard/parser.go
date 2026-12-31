package profileguard

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
)

type profileXML struct {
	ObjectPermissions []objectPermission `xml:"objectPermissions"`
	FieldPermissions  []fieldPermission  `xml:"fieldPermissions"`
	ClassAccesses     []classAccess      `xml:"classAccesses"`
}

type objectPermission struct {
	Object           string `xml:"object"`
	AllowCreate      bool   `xml:"allowCreate"`
	AllowRead        bool   `xml:"allowRead"`
	AllowEdit        bool   `xml:"allowEdit"`
	AllowDelete      bool   `xml:"allowDelete"`
	ViewAllRecords   bool   `xml:"viewAllRecords"`
	ModifyAllRecords bool   `xml:"modifyAllRecords"`
}

type fieldPermission struct {
	Field    string `xml:"field"`
	Readable bool   `xml:"readable"`
	Editable bool   `xml:"editable"`
}

type classAccess struct {
	ApexClass string `xml:"apexClass"`
	Enabled   bool   `xml:"enabled"`
}

type parsedProfile struct {
	objects map[string]objectPermission
	fields  map[string]fieldPermission
	classes map[string]classAccess
}

func parseProfile(raw []byte) (parsedProfile, error) {
	out := parsedProfile{
		objects: map[string]objectPermission{},
		fields:  map[string]fieldPermission{},
		classes: map[string]classAccess{},
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return out, nil
	}
	var p profileXML
	if err := xml.Unmarshal(raw, &p); err != nil {
		return parsedProfile{}, fmt.Errorf("profileguard: parsing profile XML: %w", err)
	}
	for _, op := range p.ObjectPermissions {
		name := strings.TrimSpace(op.Object)
		if name != "" {
			op.Object = name
			out.objects[name] = op
		}
	}
	for _, fp := range p.FieldPermissions {
		name := strings.TrimSpace(fp.Field)
		if name != "" {
			fp.Field = name
			out.fields[name] = fp
		}
	}
	for _, ca := range p.ClassAccesses {
		name := strings.TrimSpace(ca.ApexClass)
		if name != "" {
			ca.ApexClass = name
			out.classes[name] = ca
		}
	}
	return out, nil
}
