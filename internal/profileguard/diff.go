package profileguard

import (
	"fmt"
	"sort"
	"strings"
)

// CompareProfiles compares targetXML and sourceXML for objectPermissions,
// fieldPermissions, and classAccesses changes, ignoring unrelated XML tags and
// element ordering.
func CompareProfiles(file string, targetXML, sourceXML []byte) ([]PermissionChange, error) {
	before, err := parseProfile(targetXML)
	if err != nil {
		return nil, fmt.Errorf("%s (target): %w", file, err)
	}
	after, err := parseProfile(sourceXML)
	if err != nil {
		return nil, fmt.Errorf("%s (source): %w", file, err)
	}

	var changes []PermissionChange
	changes = append(changes, diffObjects(file, before.objects, after.objects)...)
	changes = append(changes, diffFields(file, before.fields, after.fields)...)
	changes = append(changes, diffClasses(file, before.classes, after.classes)...)

	sort.Slice(changes, func(i, j int) bool {
		if changes[i].File != changes[j].File {
			return changes[i].File < changes[j].File
		}
		if changes[i].Category != changes[j].Category {
			return changes[i].Category < changes[j].Category
		}
		return changes[i].Name < changes[j].Name
	})
	return changes, nil
}

func diffObjects(file string, before, after map[string]objectPermission) []PermissionChange {
	var out []PermissionChange
	for name, a := range after {
		b, ok := before[name]
		if !ok {
			out = append(out, PermissionChange{
				File: file, Category: CategoryObject, Name: name,
				Kind: KindAdded, Detail: formatObjectFlags(a),
			})
			continue
		}
		if detail := compareObjectFlags(b, a); detail != "" {
			out = append(out, PermissionChange{
				File: file, Category: CategoryObject, Name: name,
				Kind: KindModified, Detail: detail,
			})
		}
	}
	for name, b := range before {
		if _, ok := after[name]; !ok {
			out = append(out, PermissionChange{
				File: file, Category: CategoryObject, Name: name,
				Kind: KindRemoved, Detail: formatObjectFlags(b),
			})
		}
	}
	return out
}

func diffFields(file string, before, after map[string]fieldPermission) []PermissionChange {
	var out []PermissionChange
	for name, a := range after {
		b, ok := before[name]
		if !ok {
			out = append(out, PermissionChange{
				File: file, Category: CategoryField, Name: name,
				Kind: KindAdded, Detail: fmt.Sprintf("readable=%t, editable=%t", a.Readable, a.Editable),
			})
			continue
		}
		var parts []string
		if b.Readable != a.Readable {
			parts = append(parts, fmt.Sprintf("readable: %t → %t", b.Readable, a.Readable))
		}
		if b.Editable != a.Editable {
			parts = append(parts, fmt.Sprintf("editable: %t → %t", b.Editable, a.Editable))
		}
		if len(parts) > 0 {
			out = append(out, PermissionChange{
				File: file, Category: CategoryField, Name: name,
				Kind: KindModified, Detail: strings.Join(parts, ", "),
			})
		}
	}
	for name, b := range before {
		if _, ok := after[name]; !ok {
			out = append(out, PermissionChange{
				File: file, Category: CategoryField, Name: name,
				Kind: KindRemoved, Detail: fmt.Sprintf("readable=%t, editable=%t", b.Readable, b.Editable),
			})
		}
	}
	return out
}

func diffClasses(file string, before, after map[string]classAccess) []PermissionChange {
	var out []PermissionChange
	for name, a := range after {
		b, ok := before[name]
		if !ok {
			out = append(out, PermissionChange{
				File: file, Category: CategoryClass, Name: name,
				Kind: KindAdded, Detail: fmt.Sprintf("enabled=%t", a.Enabled),
			})
			continue
		}
		if b.Enabled != a.Enabled {
			out = append(out, PermissionChange{
				File: file, Category: CategoryClass, Name: name,
				Kind: KindModified, Detail: fmt.Sprintf("enabled: %t → %t", b.Enabled, a.Enabled),
			})
		}
	}
	for name, b := range before {
		if _, ok := after[name]; !ok {
			out = append(out, PermissionChange{
				File: file, Category: CategoryClass, Name: name,
				Kind: KindRemoved, Detail: fmt.Sprintf("enabled=%t", b.Enabled),
			})
		}
	}
	return out
}

func formatObjectFlags(op objectPermission) string {
	var parts []string
	add := func(label string, v bool) {
		if v {
			parts = append(parts, label+"=true")
		}
	}
	add("allowCreate", op.AllowCreate)
	add("allowRead", op.AllowRead)
	add("allowEdit", op.AllowEdit)
	add("allowDelete", op.AllowDelete)
	add("viewAllRecords", op.ViewAllRecords)
	add("modifyAllRecords", op.ModifyAllRecords)
	if len(parts) == 0 {
		return "sin permisos activos"
	}
	return strings.Join(parts, ", ")
}

func compareObjectFlags(b, a objectPermission) string {
	var parts []string
	check := func(label string, bv, av bool) {
		if bv != av {
			parts = append(parts, fmt.Sprintf("%s: %t → %t", label, bv, av))
		}
	}
	check("allowCreate", b.AllowCreate, a.AllowCreate)
	check("allowRead", b.AllowRead, a.AllowRead)
	check("allowEdit", b.AllowEdit, a.AllowEdit)
	check("allowDelete", b.AllowDelete, a.AllowDelete)
	check("viewAllRecords", b.ViewAllRecords, a.ViewAllRecords)
	check("modifyAllRecords", b.ModifyAllRecords, a.ModifyAllRecords)
	return strings.Join(parts, ", ")
}
