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

package app

import (
	"context"
	"fmt"

	"github.com/wso2/wso2-cli/internal/auth"
	"github.com/wso2/wso2-cli/internal/auth/oauthflow"
	"github.com/wso2/wso2-cli/internal/auth/session"
	"github.com/wso2/wso2-cli/internal/contexts"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// reportedOrganization is the organization a context acts in, as whoami and
// org current report it. A token that names its organization is the truth of
// where a session acts, so it wins; otherwise the organization the context
// records stands, as an id with nothing else known about it.
type reportedOrganization struct {
	// Organization is the handle, else the id: what a person or a script
	// names the organization by.
	Organization string `json:"organization"`
	// OrganizationID and OrganizationName are the token's ouId and ouName.
	OrganizationID   string `json:"organizationId,omitempty"`
	OrganizationName string `json:"organizationName,omitempty"`
	label            string
}

// organizationOf reads the organization from a stored login session, falling
// back to what the context records.
func organizationOf(stored *session.Session, recorded string) reportedOrganization {
	if stored != nil {
		if token := auth.TokenOrganization(stored.IDToken, stored.AccessToken); !token.IsZero() {
			name := token.Handle
			if name == "" {
				name = token.ID
			}
			return reportedOrganization{Organization: name, OrganizationID: token.ID,
				OrganizationName: token.Name, label: token.Label()}
		}
	}
	return reportedOrganization{Organization: recorded, label: recorded}
}

// loginSessionOf loads the selected context's login session when one is
// stored for the issuer it names, and nil otherwise.
func loginSessionOf(root string, selected contexts.Selection) *session.Session {
	if selected.Identity.Auth.Kind == contexts.KindClientCredentials {
		return nil
	}
	stored, err := (session.Store{StateRoot: root}).Load(selected.Identity.Auth.CredentialRef)
	if err != nil || !sessionServes(stored, selected.Identity.Auth.Issuer) {
		return nil
	}
	return &stored
}

// revokeUnused revokes the refresh token of an authorization that is not
// stored, best effort as at logout (ADR 0010), so nothing outlives it at the
// provider.
func (s Shell) revokeUnused(access contexts.ProductAccess, result oauthflow.Result) {
	if result.Token == nil || result.Token.RefreshToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), revokeDeadline)
	defer cancel()
	oauthflow.Revoke{Issuer: access.Issuer, IssuerID: access.IssuerID, ClientID: access.ClientID,
		RefreshToken: result.Token.RefreshToken}.Run(ctx)
}

// cloudOrganization is the ThunderID organization unit a Choreo Cloud context
// signs in to, by id, or empty when it leaves the choice to the browser.
func cloudOrganization(c contexts.Context) string {
	if !c.WSO2Cloud() {
		return ""
	}
	return c.Organization
}

// issuedIn reports the organization a token response was issued in.
func issuedIn(result oauthflow.Result) auth.Organization {
	accessToken := ""
	if result.Token != nil {
		accessToken = result.Token.AccessToken
	}
	return auth.TokenOrganization(result.IDToken, accessToken)
}

// checkConfirmedIn refuses a device-code sign-in that names no organization
// on a context that records one. checkIssuedIn lets such a token through, but
// the verification page may have signed in to any organization, so storing it
// would act in one nobody confirmed (thunder-id/thunderid#6991).
func (s Shell) checkConfirmedIn(c contexts.Context, result oauthflow.Result) error {
	want := cloudOrganization(c)
	if want == "" || issuedIn(result).ID != "" {
		return nil
	}
	return problem.New(problem.CategoryAuthPolicy, "auth.organization_unconfirmed",
		fmt.Sprintf("the organization %s could not be confirmed: the sign-in service did not say which "+
			"organization this sign-in is in", want)).
		WithRecovery(s.chooseOrganizationRecovery(c.Name, want) + " Or run choreo context edit and set kind: " +
			"oauth-browser in the login of the context; a browser sign-in is sent to the organization itself.")
}

// chooseOrganizationRecovery tells a device-code context's person how to land
// a sign-in in the organization the context records: the page asks only on a
// full sign-in, so the browser's sign-on on that device is ended first.
func (s Shell) chooseOrganizationRecovery(name, organization string) string {
	again := s.contextArgument(name)
	return fmt.Sprintf("Run choreo logout%s, open the sign-out URL it prints on the device you signed in with, "+
		"then run choreo login%s and on the sign-in page choose the organization whose id is %s.",
		again, again, organization)
}

// checkIssuedIn refuses a session issued in another organization than the
// one a Choreo Cloud context names, before it is stored: commands would
// otherwise act in an organization nobody chose. A token naming none is let
// through, since nothing in it says otherwise.
func checkIssuedIn(c contexts.Context, result oauthflow.Result) error {
	want := cloudOrganization(c)
	got := issuedIn(result)
	if want == "" || got.ID == "" || got.ID == want {
		return nil
	}
	where := "in the browser"
	if c.Login.Kind == contexts.KindOAuthDevice {
		where = "on the sign-in page"
	}
	return problem.New(problem.CategoryAuthPolicy, "auth.organization_mismatch",
		fmt.Sprintf("the identity provider issued this login in the %q organization, not in %q, which "+
			"the %q context names", got.Label(), want, c.Name)).
		WithRecovery("Run choreo org use <organization-id> with an organization this user belongs " +
			"to, or choreo org use with no argument to choose one " + where + ".")
}
