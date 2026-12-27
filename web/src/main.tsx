import { render } from 'preact';
import { App } from './components/App';
// The order of the style files counts: of two rules with the same specificity,
// the later one wins.
import './styles/tokens.css';
import './styles/base.css';
import './styles/utilities.css';
import './styles/page.css';
import './styles/notice.css';
import './styles/masthead.css';
import './styles/alerts.css';
import './styles/accounts.css';
import './styles/gauges.css';
import './styles/spend.css';
import './styles/credits.css';
import './styles/models.css';
import './styles/states.css';
import './styles/sessions.css';
import './styles/dismissed.css';
import './styles/context-bar.css';
import './styles/detail-panel.css';
import './styles/reduced-motion.css';

// The page's CSP (style-src 'self') blocks inline style attributes. Preact
// applies style objects through the CSSOM, which the CSP allows, so components
// pass computed styles as objects, never as strings.
const root = document.getElementById('app');
if (root === null) {
  throw new Error('index.html has no #app element');
}
render(<App />, root);
