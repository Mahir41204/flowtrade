import { createFileRoute } from "@tanstack/react-router";
import { LegalLayout, LegalSection } from "@/components/rf/legal-layout";

export const Route = createFileRoute("/legal/privacy")({
  component: PrivacyPage,
});

function PrivacyPage() {
  return (
    <LegalLayout title="Privacy Policy" lastUpdated="Draft — pending legal review">
      <LegalSection heading="1. Who this policy covers">
        <p>
          This policy explains what personal data FlowTrade ("we," "us," "our") collects when you
          use the FlowTrade platform, why, how long we keep it, and the rights you have over it
          under India's Digital Personal Data Protection Act, 2023 ("DPDP Act"). "You" are a "Data
          Principal" under that Act; we act as the "Data Fiduciary" for the personal data described
          below.
        </p>
      </LegalSection>

      <LegalSection heading="2. What we collect">
        <div className="overflow-x-auto rounded-md border border-border">
          <table className="w-full text-left text-xs">
            <thead className="bg-muted/40 text-foreground/80">
              <tr>
                <th className="px-3 py-2 font-medium">Category</th>
                <th className="px-3 py-2 font-medium">Examples</th>
                <th className="px-3 py-2 font-medium">Why</th>
              </tr>
            </thead>
            <tbody>
              {[
                ["Account data", "Name, email, hashed password", "Authentication, account identification"],
                ["KYC / identity data", "PAN, date of birth", "Identity verification required before real-money trading; regulatory compliance"],
                ["Broker connection data", "Broker account identifiers; broker credentials, if you opt into the stored-credential flow", "Letting FlowTrade place orders through your broker on your instruction"],
                ["Trading data", "Orders, executions, positions, strategy configuration, risk settings", "Core product function, audit trail, dispute resolution"],
                ["Device / security data", "IP address, session and device identifiers, MFA enrollment status", "Fraud prevention, account security, abuse detection"],
                ["Communications", "Emails we send you (verification, password reset, alerts) and their delivery status", "Account security, product notifications"],
              ].map(([cat, ex, why]) => (
                <tr key={cat} className="border-t border-border align-top">
                  <td className="px-3 py-2 font-medium text-foreground/80">{cat}</td>
                  <td className="px-3 py-2">{ex}</td>
                  <td className="px-3 py-2">{why}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <p>We do not collect payment card numbers or bank account details directly — see Section 7.</p>
      </LegalSection>

      <LegalSection heading="3. How we protect sensitive data">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <span className="font-medium text-foreground/80">PAN and date of birth</span> are
            encrypted at rest using AES-256-GCM before they are stored; they are decrypted only in
            memory, only when needed for a KYC or compliance operation.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Stored broker credentials</span> (only
            if you opt into that flow instead of the direct broker-login flow) are encrypted at
            rest with the same mechanism and are never logged or returned in any API response in
            plaintext.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Passwords</span> are never stored in
            plaintext or reversibly encrypted — they are hashed with bcrypt.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Session tokens</span>: your refresh
            token is stored in an <code>httpOnly</code> cookie that JavaScript cannot read; your
            access token lives only in memory in your browser tab and is discarded on reload.
            Neither is stored in <code>localStorage</code>.
          </li>
          <li>
            Optional two-factor authentication (TOTP) is available for all accounts and mandatory
            for administrative accounts.
          </li>
        </ul>
      </LegalSection>

      <LegalSection heading="4. How we use your data">
        <ul className="list-disc space-y-2 pl-5">
          <li>To operate your account and let you configure and run trading automations.</li>
          <li>To place orders with your connected broker strictly according to the strategy rules and risk limits you configured — never for any purpose you did not initiate.</li>
          <li>To verify your identity (KYC) where required for real-money features.</li>
          <li>To detect and prevent fraud, abuse, and security incidents.</li>
          <li>To send you account-security emails (verification, password reset), and product/risk alerts you've configured.</li>
          <li>To comply with applicable law, including recordkeeping obligations that may apply to algorithmic trading platforms.</li>
        </ul>
        <p>
          We do not sell your personal data. We do not use your trading data to train
          externally-shared models or to trade on our own account.
        </p>
      </LegalSection>

      <LegalSection heading="5. Who we share data with">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <span className="font-medium text-foreground/80">Your broker</span>, to place and
            manage the orders you've configured — this is the core function of the product and
            happens only for orders you authorized (directly or via an automation you deployed and
            can pause at any time).
          </li>
          <li>
            <span className="font-medium text-foreground/80">Service providers</span> who process
            data on our behalf under contract (e.g. email delivery for verification/alerts, cloud
            hosting/database infrastructure). They are bound to use data only to provide the
            service to us.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Regulators or law enforcement</span>,
            if legally required.
          </li>
        </ul>
        <p>We do not share your data with third parties for their own marketing purposes.</p>
      </LegalSection>

      <LegalSection heading="6. Data retention">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <span className="font-medium text-foreground/80">Financial and audit records</span>{" "}
            (orders, executions, risk evaluations, audit log entries) are retained in an
            append-only form and are not deleted on request, because they are the record of what
            actually happened to your money and may be required for regulatory or dispute purposes.
            Exact retention period to be set per applicable SEBI recordkeeping requirements.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Account and profile data</span> is
            retained while your account is active and for a limited period after closure for
            legal/audit purposes, then deleted or anonymized.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Verification and password-reset
            tokens</span> are single-use and expire automatically (minutes to hours) regardless of
            use.
          </li>
        </ul>
      </LegalSection>

      <LegalSection heading="7. Payments">
        <p className="italic">
          FlowTrade does not currently process subscription payments — pricing tiers have not
          launched as of this document's drafting. When payment processing is added, this section
          will describe the payment processor used and what FlowTrade does and does not store.
        </p>
      </LegalSection>

      <LegalSection heading="8. Your rights under the DPDP Act, 2023">
        <p>Subject to the Act's conditions and exceptions, you have the right to:</p>
        <ul className="list-disc space-y-2 pl-5">
          <li>Access a summary of the personal data we hold about you and how it's processed.</li>
          <li>Correct or update inaccurate or incomplete personal data.</li>
          <li>Erase personal data that is no longer necessary for the purpose it was collected — except data we are required to retain by law (Section 6).</li>
          <li>Withdraw consent for processing that relies on consent, without affecting the lawfulness of processing already carried out.</li>
          <li>Nominate another individual to exercise these rights on your behalf in the event of death or incapacity.</li>
          <li>Grievance redressal: raise a complaint with us first (Section 10); if unresolved, you may approach the Data Protection Board of India.</li>
        </ul>
        <p>To exercise these rights, contact us using the details in Section 10. We will respond within the timeframe required by the Act.</p>
      </LegalSection>

      <LegalSection heading="9. Children's data">
        <p>FlowTrade is not directed at, and is not knowingly used by, individuals under 18. We do not knowingly collect data from minors.</p>
      </LegalSection>

      <LegalSection heading="10. Contact / Grievance Officer">
        <p className="italic">Grievance Officer name, email, and postal address — required under the DPDP Act — to be finalized before adoption.</p>
      </LegalSection>

      <LegalSection heading="11. Changes to this policy">
        <p>We will notify you of material changes to this policy in-app or by email before they take effect.</p>
      </LegalSection>
    </LegalLayout>
  );
}
