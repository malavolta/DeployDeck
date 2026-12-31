package profileguard

import "testing"

func TestCompareProfiles_DetectsObjectFieldClassChanges(t *testing.T) {
	target := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Profile xmlns="http://soap.sforce.com/2006/04/metadata">
  <objectPermissions>
    <object>Account</object>
    <allowRead>true</allowRead>
    <allowEdit>false</allowEdit>
    <allowDelete>false</allowDelete>
  </objectPermissions>
  <fieldPermissions>
    <field>Account.Old__c</field>
    <readable>true</readable>
    <editable>false</editable>
  </fieldPermissions>
  <classAccesses>
    <apexClass>OldController</apexClass>
    <enabled>true</enabled>
  </classAccesses>
  <tabVisibilities>
    <tab>standard-Account</tab>
    <visibility>DefaultOn</visibility>
  </tabVisibilities>
</Profile>`)

	source := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Profile xmlns="http://soap.sforce.com/2006/04/metadata">
  <objectPermissions>
    <object>Account</object>
    <allowRead>true</allowRead>
    <allowEdit>true</allowEdit>
    <allowDelete>false</allowDelete>
  </objectPermissions>
  <fieldPermissions>
    <field>Account.New__c</field>
    <readable>true</readable>
    <editable>true</editable>
  </fieldPermissions>
  <classAccesses>
    <apexClass>OldController</apexClass>
    <enabled>false</enabled>
  </classAccesses>
  <tabVisibilities>
    <tab>standard-Account</tab>
    <visibility>Hidden</visibility>
  </tabVisibilities>
</Profile>`)

	changes, err := CompareProfiles("Admin.profile-meta.xml", target, source)
	if err != nil {
		t.Fatalf("CompareProfiles: %v", err)
	}
	if len(changes) != 4 {
		t.Fatalf("got %d changes, want 4: %+v", len(changes), changes)
	}
	// Sorted by (File, Category, Name): classAccesses, fieldPermissions (2), objectPermissions.
	if changes[0].Category != CategoryClass || changes[0].Name != "OldController" || changes[0].Kind != KindModified || changes[0].Detail != "enabled: true → false" {
		t.Errorf("changes[0] = %+v", changes[0])
	}
	if changes[1].Category != CategoryField || changes[1].Name != "Account.New__c" || changes[1].Kind != KindAdded {
		t.Errorf("changes[1] = %+v", changes[1])
	}
	if changes[2].Category != CategoryField || changes[2].Name != "Account.Old__c" || changes[2].Kind != KindRemoved {
		t.Errorf("changes[2] = %+v", changes[2])
	}
	if changes[3].Category != CategoryObject || changes[3].Name != "Account" || changes[3].Kind != KindModified || changes[3].Detail != "allowEdit: false → true" {
		t.Errorf("changes[3] = %+v", changes[3])
	}
}

func TestCompareProfiles_IgnoresUnrelatedChangesAndReordering(t *testing.T) {
	target := []byte(`<Profile>
  <classAccesses><apexClass>A</apexClass><enabled>true</enabled></classAccesses>
  <classAccesses><apexClass>B</apexClass><enabled>false</enabled></classAccesses>
  <layoutAssignments><layout>Account-Old</layout></layoutAssignments>
</Profile>`)
	source := []byte(`<Profile>
  <classAccesses><apexClass>B</apexClass><enabled>false</enabled></classAccesses>
  <classAccesses><apexClass>A</apexClass><enabled>true</enabled></classAccesses>
  <layoutAssignments><layout>Account-New</layout></layoutAssignments>
</Profile>`)

	changes, err := CompareProfiles("User.profile-meta.xml", target, source)
	if err != nil {
		t.Fatalf("CompareProfiles: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("expected 0 changes, got %+v", changes)
	}
}
