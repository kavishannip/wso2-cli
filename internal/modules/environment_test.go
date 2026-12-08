// Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.

package modules

import (
	"slices"
	"strings"
	"testing"
)

// TestAModuleSeesOnlyTheCertificateFile pins the environment a module process
// is launched with: nothing from the shell's own environment except the one
// variable that names public trust material. A credential a CI runner exports
// must never reach a binary that was downloaded moments ago.
func TestAModuleSeesOnlyTheCertificateFile(t *testing.T) {
	t.Setenv("CHOREO_SOME_SECRET", "not-for-modules")
	t.Setenv("CHOREO_HOME", "/nowhere")
	t.Setenv(CAFileEnvVar, "")

	for _, entry := range SanitizedEnvironment("reference") {
		if entry == CAFileEnvVar+"=" || slices.Contains([]string{"CHOREO_SOME_SECRET=not-for-modules", "CHOREO_HOME=/nowhere"}, entry) {
			t.Errorf("a module was handed %q", entry)
		}
	}

	t.Setenv(CAFileEnvVar, "/certs/deployment.pem")
	environment := SanitizedEnvironment("reference")
	if !slices.Contains(environment, CAFileEnvVar+"=/certs/deployment.pem") {
		t.Errorf("the certificate file was withheld from the module: %q", environment)
	}
	for _, entry := range environment {
		if entry == "CHOREO_SOME_SECRET=not-for-modules" || entry == "CHOREO_HOME=/nowhere" {
			t.Errorf("a module was handed %q", entry)
		}
	}
}

// TestAModuleSeesItsOwnNamespaceVariablesOnly pins the one deliberate leak: a
// secret a user exports under the module's own prefix reaches that module and
// no other, so a bootstrap can be handed an administrator password.
func TestAModuleSeesItsOwnNamespaceVariablesOnly(t *testing.T) {
	t.Setenv("CHOREO_IAM_ADMIN_PASSWORD", "secret-for-iam")
	t.Setenv("CHOREO_APIM_ADMIN_PASSWORD", "secret-for-apim")
	t.Setenv("CHOREO_IAM_EMPTY", "")
	t.Setenv("CHOREO_HOME", "/nowhere")

	environment := SanitizedEnvironment("iam")
	if !slices.Contains(environment, "CHOREO_IAM_ADMIN_PASSWORD=secret-for-iam") {
		t.Errorf("the module's own variable was withheld: %q", environment)
	}
	for _, entry := range environment {
		if strings.HasPrefix(entry, "CHOREO_APIM_") || strings.HasPrefix(entry, "CHOREO_HOME") ||
			entry == "CHOREO_IAM_EMPTY=" {
			t.Errorf("a module was handed %q", entry)
		}
	}
}

// TestADeclaringModuleSeesNoWSO2VariableButTheCertificateFile pins the
// declaration environment: a module asked what commands it serves runs no
// command, so it is handed nothing under its own prefix or any other.
func TestADeclaringModuleSeesNoWSO2VariableButTheCertificateFile(t *testing.T) {
	t.Setenv("CHOREO_REFERENCE_SECRET", "not-for-declaration")
	t.Setenv("CHOREO_HOME", "/nowhere")
	t.Setenv(CAFileEnvVar, "/certs/deployment.pem")

	environment := DeclarationEnvironment()
	if !slices.Contains(environment, CAFileEnvVar+"=/certs/deployment.pem") {
		t.Errorf("the certificate file was withheld from declaration: %q", environment)
	}
	for _, entry := range environment {
		if strings.HasPrefix(entry, "CHOREO_") && !strings.HasPrefix(entry, CAFileEnvVar+"=") {
			t.Errorf("a declaring module was handed %q", entry)
		}
	}
}

func TestAModuleNeverSeesTheShellsOwnCredentialVariables(t *testing.T) {
	// The apim bootstrap suggests CHOREO_APIM_CLIENT_SECRET for the identity's
	// own secret, which sits under the module's prefix. The shell reads it;
	// the module must not.
	t.Setenv("CHOREO_APIM_CLIENT_SECRET", "the-shells-secret")
	t.Setenv("CHOREO_APIM_ADMIN_PASSWORD", "the-modules-secret")

	environment := SanitizedEnvironment("apim", "CHOREO_APIM_CLIENT_SECRET")
	if slices.Contains(environment, "CHOREO_APIM_CLIENT_SECRET=the-shells-secret") {
		t.Errorf("the shell's credential variable reached the module: %q", environment)
	}
	if !slices.Contains(environment, "CHOREO_APIM_ADMIN_PASSWORD=the-modules-secret") {
		t.Errorf("the module's own variable was withheld: %q", environment)
	}
}
