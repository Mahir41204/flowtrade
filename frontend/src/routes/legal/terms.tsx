import { createFileRoute, Link } from "@tanstack/react-router";
import { LegalLayout, LegalSection } from "@/components/rf/legal-layout";

export const Route = createFileRoute("/legal/terms")({
  component: TermsPage,
});

function TermsPage() {
  return (
    <LegalLayout title="Terms of Service" lastUpdated="Draft — pending legal review">
      <LegalSection heading="1. What FlowTrade is">
        <p>
          FlowTrade is a software platform that lets a user select, configure, and run
          rules-based trading strategies against their own brokerage account, and review paper
          (simulated) results before committing real capital. Every strategy is a deterministic,
          published ruleset — FlowTrade does not use discretionary human judgment to pick trades
          on your behalf, and does not claim any strategy will be profitable.
        </p>
        <p className="font-medium text-foreground/80">FlowTrade is not:</p>
        <ul className="list-disc space-y-2 pl-5">
          <li>
            A stockbroker. We do not hold your funds or securities, and we do not execute trades
            directly against an exchange. Real-money orders are placed through your own account at
            a SEBI-registered broker (currently Motilal Oswal is the only live integration) using
            credentials or an authorization you provide.
          </li>
          <li>
            A Research Analyst (RA) or Investment Adviser (IA) under SEBI's regulations. Nothing in
            the product is personalized investment advice. The strategies on the marketplace are
            general-purpose, rules-based algorithms available to every user on the same terms — not
            recommendations tailored to your financial situation.
          </li>
          <li>
            A guarantee of any outcome. See Section 6 and the separate{" "}
            <Link to="/legal/risk-disclosure" className="text-primary hover:underline">
              Risk Disclosure Document
            </Link>
            , which you must read before enabling live trading.
          </li>
        </ul>
      </LegalSection>

      <LegalSection heading="2. Eligibility">
        <p>
          You must be at least 18 years old, capable of entering into a binding contract under the
          Indian Contract Act, 1872, and — for any feature that places real orders — hold a valid
          trading and demat account with a broker FlowTrade supports. You are responsible for
          ensuring your use of FlowTrade complies with the laws applicable to you, including SEBI's
          regulations on algorithmic trading.
        </p>
      </LegalSection>

      <LegalSection heading="3. Your account">
        <ul className="list-disc space-y-2 pl-5">
          <li>You must provide accurate information at registration and keep it current, including for KYC purposes (Section 5).</li>
          <li>You are responsible for the security of your FlowTrade login credentials and for all activity under your account. Enable two-factor authentication where offered.</li>
          <li>You must notify us promptly of any unauthorized access to your account.</li>
        </ul>
      </LegalSection>

      <LegalSection heading="4. How real-money trading works on FlowTrade">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <span className="font-medium text-foreground/80">Broker connection.</span> To trade
            with real money, you connect your own broker account. In the default flow, you
            authenticate directly on your broker's own login page — FlowTrade never sees your
            broker password. An advanced, opt-in flow lets you store broker credentials with
            FlowTrade (encrypted at rest) so automated strategies can re-authenticate without your
            daily involvement; you may revoke this at any time by disconnecting the broker.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Deployment gates.</span> Before a
            strategy can trade real money for a given (user, strategy) pair, it must have run in
            paper mode for a minimum probation period, your KYC must be verified, the strategy must
            be marked SEBI-registered by FlowTrade's own compliance process, and you must
            affirmatively confirm you understand you are deploying real capital. These gates exist
            to slow down real-money deployment, not to represent a regulatory approval of any
            specific strategy's suitability for you.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Risk controls.</span> Every order —
            whether generated automatically by a strategy or placed manually by you — passes
            through FlowTrade's risk engine, which enforces position size, sector, correlation,
            drawdown, and other limits you configure. These limits reduce, but do not eliminate,
            the risk of loss. A "kill switch" lets you halt all trading instantly.
          </li>
          <li>
            <span className="font-medium text-foreground/80">You remain responsible.</span> You are
            solely responsible for monitoring any automation you deploy, for the capital you
            allocate to it, and for any losses that result. FlowTrade does not place discretionary
            trades on your behalf beyond executing the rules you selected and configured.
          </li>
        </ul>
      </LegalSection>

      <LegalSection heading="5. KYC and identity information">
        <p>
          Certain features (including any real-money deployment) require identity verification
          (KYC), including your PAN and date of birth. This information is encrypted at rest and is
          used solely for identity verification and regulatory compliance purposes — see the{" "}
          <Link to="/legal/privacy" className="text-primary hover:underline">
            Privacy Policy
          </Link>{" "}
          for full detail on how it is collected, stored, and protected.
        </p>
      </LegalSection>

      <LegalSection heading="6. No investment advice; no guaranteed returns">
        <p>
          Nothing on FlowTrade — including strategy descriptions, backtest results, or marketplace
          performance statistics — is a recommendation to buy or sell any security, or a promise of
          any particular outcome. Backtested and simulated results have material limitations (see
          the Risk Disclosure Document) and do not guarantee future performance. Some strategies on
          the marketplace rank securities using <span className="font-medium text-foreground/80">simulated financial data</span> rather
          than real company fundamentals; these are clearly labeled and are restricted to paper
          trading only. Past performance of any strategy, live or paper, is not indicative of
          future results.
        </p>
      </LegalSection>

      <LegalSection heading="7. Fees">
        <p className="italic">
          Pricing and subscription tiers have not been finalized as of this document's drafting and
          will be added here before any commercial launch.
        </p>
      </LegalSection>

      <LegalSection heading="8. Acceptable use">
        <p>
          You agree not to: use FlowTrade for any unlawful purpose; attempt to circumvent the risk
          engine, deployment gates, or other safety controls; interfere with the platform's
          operation or other users' access; reverse engineer the platform except as permitted by
          law; or use automated means to access FlowTrade outside of the features we provide for
          that purpose.
        </p>
      </LegalSection>

      <LegalSection heading="9. Intellectual property">
        <p>
          FlowTrade and its strategy implementations, software, and content are owned by us or our
          licensors. You retain ownership of your own account configuration and data. We do not
          claim ownership of your trading results.
        </p>
      </LegalSection>

      <LegalSection heading="10. Disclaimers and limitation of liability">
        <p>
          FlowTrade is provided "as is" without warranties of any kind, express or implied,
          including fitness for a particular purpose. To the maximum extent permitted by law, we
          are not liable for trading losses, lost profits, or any indirect, incidental, or
          consequential damages arising from your use of the platform, including from strategy
          performance, execution delays, broker-side failures, market data errors, or service
          interruptions. Nothing in this section limits liability that cannot be limited under
          applicable law.
        </p>
      </LegalSection>

      <LegalSection heading="11. Indemnification">
        <p>
          You agree to indemnify FlowTrade against claims arising from your breach of these Terms,
          your violation of applicable law, or your trading activity conducted through the
          platform.
        </p>
      </LegalSection>

      <LegalSection heading="12. Termination">
        <p>
          You may stop using FlowTrade and disconnect your broker at any time. We may suspend or
          terminate your account for violation of these Terms, suspected fraud, or as required by
          law. We will make reasonable efforts to notify you and preserve your access to your own
          trade history and records on termination, subject to our data retention obligations.
        </p>
      </LegalSection>

      <LegalSection heading="13. Changes to these Terms">
        <p>We may update these Terms from time to time. Material changes will be notified in-app or by email before they take effect.</p>
      </LegalSection>

      <LegalSection heading="14. Governing law and dispute resolution">
        <p>
          These Terms are governed by the laws of India. Disputes are subject to the exclusive
          jurisdiction of the courts of <em>[city — to be finalized]</em>, India, without prejudice
          to any SEBI grievance mechanism (SCORES) that may separately apply once FlowTrade holds
          an applicable SEBI registration.
        </p>
      </LegalSection>

      <LegalSection heading="15. Contact">
        <p>Questions about these Terms: <em>[support email — to be finalized]</em>.</p>
      </LegalSection>
    </LegalLayout>
  );
}
