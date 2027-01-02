# Changelog

## [0.1.11](https://github.com/MunifTanjim/argus/compare/0.1.10...0.1.11) (2027-01-02)


### Features

* add ssh links ([910297f](https://github.com/MunifTanjim/argus/commit/910297fbc9af70024c4bbcaa7ce30b7eded6de74))
* **app:** attach images to prompts ([095a922](https://github.com/MunifTanjim/argus/commit/095a922355149229dc49eb5e9214ab2fc1c0ea99))
* **cli:** add argus screen commands and browser viewer ([7468c81](https://github.com/MunifTanjim/argus/commit/7468c81163405de075646cd0281383597908842f))
* **client:** resume node links on switch ([d0b03b1](https://github.com/MunifTanjim/argus/commit/d0b03b146fe963ffbb92e37515146660bc682fab))
* **client:** upgrade node links to tcp ([1b09c29](https://github.com/MunifTanjim/argus/commit/1b09c292d9a112fad10aded5f2cc8bcbdeab1d18))
* find and control agents in Rex ([51c570c](https://github.com/MunifTanjim/argus/commit/51c570c9ffd37556f32889feba194dfaa63756ba))
* **gateway:** send p2p tokens and endpoints ([22d6b97](https://github.com/MunifTanjim/argus/commit/22d6b9701dbd1c384fa284da4333516e5fdd1c26))
* image paste into Rex sessions ([0ae22a0](https://github.com/MunifTanjim/argus/commit/0ae22a06a61895f5da41cd10b89aff17c84bc3f9))
* live terminal, spawn, and bash mode on Rex ([07ce2ac](https://github.com/MunifTanjim/argus/commit/07ce2acf631b623119e688594455f94e6ca2f436))
* node terminal shells on Rex ([7815600](https://github.com/MunifTanjim/argus/commit/7815600af825102811f7b4cb00fa23de0d708924))
* **node:** add p2p listener ([20510d9](https://github.com/MunifTanjim/argus/commit/20510d9c6121e655b89d44df58dbb7926637db50))
* **node:** add resumable link sessions ([f568479](https://github.com/MunifTanjim/argus/commit/f568479160b240ed56f4ffea4ca748ae04ce0c8f))
* **node:** name a spawned session in its agent ([a97c964](https://github.com/MunifTanjim/argus/commit/a97c9643691878d53b90bb7b91c1958caedd8588))
* **node:** open peer channels directly ([562c5e6](https://github.com/MunifTanjim/argus/commit/562c5e655c70e9d0e9bc4a90083161c4742d31ce))
* **node:** serve simulator screens over direct links ([902979e](https://github.com/MunifTanjim/argus/commit/902979e5b21c1dd18bcc106df6f4e4bc4e23623a))
* **opencode:** answer subagent prompts from the root session ([8fb81d9](https://github.com/MunifTanjim/argus/commit/8fb81d9138f710467b7895fde2c3bb286302435b))
* **opencode:** hide subagent sessions from the session list ([3e6e006](https://github.com/MunifTanjim/argus/commit/3e6e006614e2160dc181ddfda925caa36bd3ab60))
* **opencode:** show running subagents on the root session ([9213bfe](https://github.com/MunifTanjim/argus/commit/9213bfe67aacd24978264bf4135cd7d6c878db0a))
* **tui:** add a name field to the spawn form ([9101f23](https://github.com/MunifTanjim/argus/commit/9101f23924e62dd1ed0230c20fd535926d455a2d))
* **tui:** ask for confirmations in popups ([a31bbb7](https://github.com/MunifTanjim/argus/commit/a31bbb7ea57e7d9b664fadb8baebef62bfe5181b))
* **tui:** dim focus colors while the terminal is blurred ([ea4ea98](https://github.com/MunifTanjim/argus/commit/ea4ea98e14f4396116dda75cb603f63de8fa71f8))
* **tui:** dim the dock rules when the terminal loses focus ([be87939](https://github.com/MunifTanjim/argus/commit/be87939942f1d5d55f9b7ec26f3f025c34fac661))
* **tui:** follow node paths ([ba88080](https://github.com/MunifTanjim/argus/commit/ba880803d00cae25e1ebb9ecbc72dc10d16794b8))
* **tui:** go to Home's session list with open home ([7ff9dd5](https://github.com/MunifTanjim/argus/commit/7ff9dd5ed4a246bb02cfcd1e75d7ed8f27349095))
* **tui:** make the spawn prompt optional ([f9f8dd8](https://github.com/MunifTanjim/argus/commit/f9f8dd84d138628a1680bc00a79c7020e49c44d8))
* **tui:** mark the session card cursor with a wide stripe ([458d7d7](https://github.com/MunifTanjim/argus/commit/458d7d73da63c6a712f34948906dd18606f0c830))
* **tui:** open a node screen from the node in context ([d6237ce](https://github.com/MunifTanjim/argus/commit/d6237ce2d9ee4f0b1eb150b1b934d0850203befe))
* **tui:** refresh the transcript with gr ([629822c](https://github.com/MunifTanjim/argus/commit/629822c1cfe7236338e761cbce7293787841feb0))
* **tui:** render the live screen with libghostty ([296f20d](https://github.com/MunifTanjim/argus/commit/296f20d66292b1641eaf8dbcaea1416b05ae1622))


### Bug Fixes

* **claude:** make scans safe to stop and swap ([5f5c2ed](https://github.com/MunifTanjim/argus/commit/5f5c2ed8a7970491bb1da633f9abe4dd0fd6fa9c))
* **claude:** match the session status to Claude's status line ([413942e](https://github.com/MunifTanjim/argus/commit/413942e2de6cdfc48ca6d93f802b89af559de4e7))
* **claude:** skip caching unsettled file stamps ([a09d516](https://github.com/MunifTanjim/argus/commit/a09d5163e726bfce846475c5cf5676dba4417bac))
* **cli:** keep client warnings off command output below debug ([aaa4a1f](https://github.com/MunifTanjim/argus/commit/aaa4a1fd1052ee94ae43561959b96860efbf01e2))
* **cli:** send the open result before early stream messages ([10bb9c1](https://github.com/MunifTanjim/argus/commit/10bb9c129c44032ab3b014b7628aa5ce5b433d24))
* **codex:** ask the owning node's daemon ([f08e4fc](https://github.com/MunifTanjim/argus/commit/f08e4fc6dc032174beeb46b00899c992155ed46a))
* name the node that serves no screens ([b664f09](https://github.com/MunifTanjim/argus/commit/b664f097a3b0232f26730a36172d38976f2c5d49))
* **node:** deliver messages while only subagents run ([1494dd9](https://github.com/MunifTanjim/argus/commit/1494dd9f8bd463778a9aed6db1713570611da280))
* **node:** do not replace a subscription registry ([b876690](https://github.com/MunifTanjim/argus/commit/b8766905ad64f5516a39c216d54e112795dee901))
* **node:** group a mirror with a session that stays ([02e1c55](https://github.com/MunifTanjim/argus/commit/02e1c552300e4c4c461c34dacc4bd7943db718fd))
* **node:** handle a channel's terminal input in order ([f8b7506](https://github.com/MunifTanjim/argus/commit/f8b7506da685f6d3beda95f4df3ca03d292b4ff0))
* **node:** keep a spawned claude starting until it reports its transcript ([c3dbee9](https://github.com/MunifTanjim/argus/commit/c3dbee957d4f51e4e4e8be595e50433b4866d59d))
* **node:** keep a stream resubscribed under the same id ([90524c6](https://github.com/MunifTanjim/argus/commit/90524c6759aee1d5b904ee96a4200ae1dd6d2226))
* **node:** report a new terminal's directory ([adbf0d6](https://github.com/MunifTanjim/argus/commit/adbf0d6d27b976c0c2335c5247ed9a3f50d6ca3b))
* **node:** send one notice for a child's claude question ([4d3133f](https://github.com/MunifTanjim/argus/commit/4d3133f8a219b0981266f0c54256e532a60ec366))
* **node:** show a spawned opencode or pi session without a prompt as idle ([bfd43be](https://github.com/MunifTanjim/argus/commit/bfd43bebff2369fbebb6f197cfc1bd5ee90a6249))
* **node:** stop discoverer pumps and rescans ([76f8f28](https://github.com/MunifTanjim/argus/commit/76f8f28dd2c512ba94ce046238d9345592d32f51))
* **tui:** hide the composer in a subagent's trace ([6cec56b](https://github.com/MunifTanjim/argus/commit/6cec56b4fe5e1a468b904826380d9acdeaae920d))
* **tui:** load a node that joins after the reconnect ([33fb59e](https://github.com/MunifTanjim/argus/commit/33fb59e2b8c3dfdb42da39465f5a2f16a40ceccd))
* **tui:** paste only plain text ([8671501](https://github.com/MunifTanjim/argus/commit/8671501deff6f9fb01978bfa168dc35684709c48))
* **tui:** read any clipboard image type ([d9f3be6](https://github.com/MunifTanjim/argus/commit/d9f3be64681ce15121c67b810a20f82f13a5becb))
* **tui:** resync after the client drops events ([38d2594](https://github.com/MunifTanjim/argus/commit/38d2594873a5996dedd769597637566c5140a04e))
* **tui:** send live screen keys without a wait for each reply ([ed310a8](https://github.com/MunifTanjim/argus/commit/ed310a8132de6c1dea7ae999fbd54013717bd681))
* **tui:** show the agent session id in the session hovercard ([07a9a0e](https://github.com/MunifTanjim/argus/commit/07a9a0e7b28ee4f060fec0fb187537f8c6152d21))
* **tui:** type a space in a multi-select question's custom answer ([2b2fcf0](https://github.com/MunifTanjim/argus/commit/2b2fcf0152b0c5cb82ee2ae70ef98019d8970c2a))
* use mux-neutral wording for tmux and Rex ([d6699b9](https://github.com/MunifTanjim/argus/commit/d6699b9fa8d5cd7c5e116d5a7838f04c2d6e6327))


### Performance Improvements

* **tui:** read the model through a pointer ([5e91fcd](https://github.com/MunifTanjim/argus/commit/5e91fcde09981e9a5951ba2b2eeb1bb1a75e5271))

## [0.1.10](https://github.com/MunifTanjim/argus/compare/0.1.9...0.1.10) (2026-12-20)


### Features

* add custom themes ([e26e3b8](https://github.com/MunifTanjim/argus/commit/e26e3b8f6375f0f19975bf826fba51c7fe051be8))
* **cli:** add config validate command ([c934848](https://github.com/MunifTanjim/argus/commit/c934848b4a903c5b92f7ce007743da382558f0bc))
* **cli:** send and kill sessions as the user ([4744f13](https://github.com/MunifTanjim/argus/commit/4744f13b3c3837c0cef0933b527342b20dc6532a))
* **cli:** spawn sessions as the user ([41b5cff](https://github.com/MunifTanjim/argus/commit/41b5cff9d3e5ef3a2c1c74eb3e41630f8aa07fb6))
* **node:** code for no-caller session current ([684edcc](https://github.com/MunifTanjim/argus/commit/684edccdd40ff6211279020bf044413d064dfe39))
* **node:** return outward ids from spawn and kill ([fac64d1](https://github.com/MunifTanjim/argus/commit/fac64d134df59d9df8ace475f2d7eae53765ac1a))
* **tui:** show agent-facing id as session id ([73fed14](https://github.com/MunifTanjim/argus/commit/73fed14df3bd2e0e3b2779869e23f6a25613e295))
* **tui:** show config problems in a popup ([e7f046e](https://github.com/MunifTanjim/argus/commit/e7f046e0d66d0d6e2458c8d753a160ac53f4d827))
* **tui:** skip expanded group headers in session sidebar cursor ([769ec12](https://github.com/MunifTanjim/argus/commit/769ec1265d4386066992353787a01e49b3accda1))

## [0.1.9](https://github.com/MunifTanjim/argus/compare/0.1.8...0.1.9) (2026-12-20)


### Bug Fixes

* use stored tmux name for dotted spawn folders ([c485fb0](https://github.com/MunifTanjim/argus/commit/c485fb00e4efc4cf1636767d4aad16fcf55e90a7))

## [0.1.8](https://github.com/MunifTanjim/argus/compare/0.1.7...0.1.8) (2026-12-20)


### Bug Fixes

* sync push per node and recover gone endpoints ([db3695d](https://github.com/MunifTanjim/argus/commit/db3695df284cd0870eb361f1ed7876a4e30d6e90))

## [0.1.7](https://github.com/MunifTanjim/argus/compare/0.1.6...0.1.7) (2026-12-19)


### Features

* **claude:** deliver prompts with images ([5df2e59](https://github.com/MunifTanjim/argus/commit/5df2e590e793fd787243ab7c57b55bb861089f62))
* **claude:** fold argus messages to one line ([94347cf](https://github.com/MunifTanjim/argus/commit/94347cfb83e775bf278d47e5de423987502db322))
* **claude:** open one argus message frame with a click ([b9ad64c](https://github.com/MunifTanjim/argus/commit/b9ad64c7d61f322f2f0eccced44046434920b54d))
* **claude:** summarize Monitor, SendMessage and ScheduleWakeup rows ([8770077](https://github.com/MunifTanjim/argus/commit/8770077410d02721b1e9b24a3db13666189564f4))
* **cli:** add session open ([223bea4](https://github.com/MunifTanjim/argus/commit/223bea46eda85f6a6fe596a9bdfb96a1880fa96b))
* **node:** take image attachments on sessions.input ([e278364](https://github.com/MunifTanjim/argus/commit/e27836429aa774c25b57560f7afedffb0c61dbeb))
* share the app's palettes with the TUI and match the terminal to them ([5fec2a8](https://github.com/MunifTanjim/argus/commit/5fec2a80c7f517217ed3b37e64be8a8aa65073cd))
* **tui:** add a single-session mode ([4debd44](https://github.com/MunifTanjim/argus/commit/4debd44f8075a9ba1284af35f637f5aa4b09b967))
* **tui:** add status tiles and Blocked and Waiting sections to home ([a07dd67](https://github.com/MunifTanjim/argus/commit/a07dd67ff0d911df5114247bd67f0754e832e32e))
* **tui:** add the session header, chips and tasks popup ([632678a](https://github.com/MunifTanjim/argus/commit/632678add82e6ed676ade78afb1b61152505b8f5))
* **tui:** attach clipboard images ([90b7959](https://github.com/MunifTanjim/argus/commit/90b7959bd25ec91639974c40b775d72427dd70e1))
* **tui:** border the top bar and footer, drop the live screen box ([46142cb](https://github.com/MunifTanjim/argus/commit/46142cb42a87538204af73d23b759b1e64d5198a))
* **tui:** derive the theme from the terminal's colors ([9bab86b](https://github.com/MunifTanjim/argus/commit/9bab86be403cdcb42006d343ab6e8bc38ab4a07d))
* **tui:** draw a rule between markdown table rows ([7c40a4c](https://github.com/MunifTanjim/argus/commit/7c40a4c09242a2aac14bd84286bde3c1cbe621a0))
* **tui:** draw session cards like the app ([5b5d911](https://github.com/MunifTanjim/argus/commit/5b5d9116e9bedf27cd6be453a47b0a25f7e59a6b))
* **tui:** draw the live screen box against the dividers ([73b0e3b](https://github.com/MunifTanjim/argus/commit/73b0e3b5ede6b854e52d9b6bb8e4dc060f8bb40d))
* **tui:** fold agent messages to one line ([bb7c68e](https://github.com/MunifTanjim/argus/commit/bb7c68edd73cf858e1b8bdd5dd79ca59a6cd6cd0))
* **tui:** fold the status groups of the sessions tab ([9506aae](https://github.com/MunifTanjim/argus/commit/9506aae707f9192104e5535884ab0df7e2cad2f0))
* **tui:** follow a single session across panes ([52fcd97](https://github.com/MunifTanjim/argus/commit/52fcd972e245f9c447a58f149adabd9e197e117b))
* **tui:** narrow the transcript gutter and join the rules to the edges ([ee05da7](https://github.com/MunifTanjim/argus/commit/ee05da758fb1a107d8fea38b04d8ab64cab19a24))
* **tui:** open a sidebar row on one click ([e381999](https://github.com/MunifTanjim/argus/commit/e381999e821e8ce50e645cb19542141b6fe270c0))
* **tui:** open a transcript row on a double click ([5045bf1](https://github.com/MunifTanjim/argus/commit/5045bf17701793baca947bad15a23bab4936b9bb))
* **tui:** open sidebar rows from the live screen ([774de1e](https://github.com/MunifTanjim/argus/commit/774de1ed021dfa55c8a4763e8b560d1e66163229))
* **tui:** prefetch the transcript of a session that awaits input ([1ab6404](https://github.com/MunifTanjim/argus/commit/1ab6404d70db6379224204bd88df4eaa73cc04a0))
* **tui:** preview more claude tools and show Write as code ([addb8fb](https://github.com/MunifTanjim/argus/commit/addb8fbf90ea489d1de2781d8dce142d9ab8e807))
* **tui:** redesign the history view ([3e8bb9f](https://github.com/MunifTanjim/argus/commit/3e8bb9fd64a290cf337e4361a11aff454d6cd625))
* **tui:** redraw transcript rows like the app ([7dd513b](https://github.com/MunifTanjim/argus/commit/7dd513bd501e1e88e673cffec1f6ea72582660dc))
* **tui:** restyle the sidebar and add a one-cell margin ([3c5ba94](https://github.com/MunifTanjim/argus/commit/3c5ba94a840a47eb7089222b39367e9ef3afe617))
* **tui:** run the tui on a single session ([6f757b2](https://github.com/MunifTanjim/argus/commit/6f757b29110b9614d403ce5129076ac11f5bae5e))
* **tui:** show queued prompts at the bottom of the transcript ([b43e98f](https://github.com/MunifTanjim/argus/commit/b43e98fbaa1cd84a5f821baa670879fb020014e8))
* **tui:** show tool groups as a timeline, with drill-in frames and session info ([a49ba82](https://github.com/MunifTanjim/argus/commit/a49ba82195fc7a2547c04ea19a8e7635cd67921c))
* **tui:** support hiding session card meta line ([234b045](https://github.com/MunifTanjim/argus/commit/234b045a3667b3d1ad6f1902d38899a2ef667e4c))
* **tui:** trim key hints and make help follow the focused view ([d818081](https://github.com/MunifTanjim/argus/commit/d8180811c06b3baef8ecf0e83fff12af58c0adb8))
* **tui:** trim the top bar of a single session ([14b293d](https://github.com/MunifTanjim/argus/commit/14b293d0aed1fc3df6aa72ae57afbbca865be023))


### Bug Fixes

* **claude:** color in-process teammate messages ([c8ffca5](https://github.com/MunifTanjim/argus/commit/c8ffca55818abf5af7f15a39f5550a5877e290d2))
* **claude:** read every teammate message ([f132f50](https://github.com/MunifTanjim/argus/commit/f132f509928a46b2a8f1f2803d8f017d6e072ccf))
* **client:** reopen a node channel the gateway dropped ([55def40](https://github.com/MunifTanjim/argus/commit/55def40e43991ecdffe9fe2b8248b4adecd6e869))
* **client:** retry a node open stalled on a replaced uplink ([115b8c3](https://github.com/MunifTanjim/argus/commit/115b8c364dcb5241efcc6c998d3e25382c0f2ae7))
* **gateway:** reopen channels on a replaced uplink ([52bab13](https://github.com/MunifTanjim/argus/commit/52bab13d5140cbd580c105599eea5ff4e3ce93ee))
* **gateway:** report a replaced node uplink offline before online ([46dd8f5](https://github.com/MunifTanjim/argus/commit/46dd8f5a2b3d468d16d00ceb469fbff564a5c172))
* **tui:** drop blank lines after thinking text ([e6ba05f](https://github.com/MunifTanjim/argus/commit/e6ba05fb6d9aa27b09c89a576c3cb3b580552d29))
* **tui:** keep commas inside question answers ([ea86609](https://github.com/MunifTanjim/argus/commit/ea866098350e38a8c9225c0a6d478262f25f5740))
* **tui:** keep the transcript following across layout changes ([2996c95](https://github.com/MunifTanjim/argus/commit/2996c957fbbe04ead944d645fcaa47a65b43a8e7))

## [0.1.6](https://github.com/MunifTanjim/argus/compare/0.1.5...0.1.6) (2026-12-13)


### Features

* add project.add method ([b14d00d](https://github.com/MunifTanjim/argus/commit/b14d00d9f0951f6009b616787bdc7c7c4735069e))
* **claude:** answer claude's "switch model?" question in the app ([156df5e](https://github.com/MunifTanjim/argus/commit/156df5eaf74efaa466e53bbf899ee3f81b51312a))
* **claude:** show a card while Claude shows its own dialog ([831a209](https://github.com/MunifTanjim/argus/commit/831a209abe9a56384d3475c52371e8f887537c71))
* **cli:** add project add command ([d36db5a](https://github.com/MunifTanjim/argus/commit/d36db5a406d69825fd7c1f9c13b6ef949d7a6c98))
* **codex:** report session last activity from the rollout ([fb1d81d](https://github.com/MunifTanjim/argus/commit/fb1d81daafe2c8d853598486d0ae6b3a43da7dd8))
* open a run in a sheet, with a setting for how it is summed up ([5e65703](https://github.com/MunifTanjim/argus/commit/5e657030fce539220774fca1a828be729291f51a))
* **pi:** report session last activity from the session file ([16eb8b7](https://github.com/MunifTanjim/argus/commit/16eb8b78f5246f19d0fd34ac0ca82bebd21d744f))
* record all worktrees of known projects ([9eb9770](https://github.com/MunifTanjim/argus/commit/9eb9770a17085516cf4bef1ce5163f9f494710a3))
* summarize a folded run in words, with its git operations ([c806f79](https://github.com/MunifTanjim/argus/commit/c806f79ae418d6e32004054e97b6b60f89bc19bd))
* summarize tool call groups on the node ([f5d1cad](https://github.com/MunifTanjim/argus/commit/f5d1cad941eb8356cd37e414f90f6808ad3d2808))
* **tui:** add project from projects view ([9b2dcfd](https://github.com/MunifTanjim/argus/commit/9b2dcfda986288fe92e3193cf5bfd20853eb0782))
* **tui:** cache transcripts on disk ([327c4fc](https://github.com/MunifTanjim/argus/commit/327c4fc6905963566fbdb67790e21f477dc5388a))
* **tui:** keep the running tool out of its folded group ([daf1181](https://github.com/MunifTanjim/argus/commit/daf1181c7c19bac80920b5704fcfb0aeda5c608d))
* **tui:** move focus with &lt;C-w&gt; pane keys from the composer ([8bbd035](https://github.com/MunifTanjim/argus/commit/8bbd035ab1531eed4ceed8d21dc6fd481a6c63fe))
* **tui:** show the switch question and the terminal dialog card ([a3c33e4](https://github.com/MunifTanjim/argus/commit/a3c33e490abe362597f2808df919b3281a8d7531))
* **tui:** sort session lists by last activity like the app ([db37f38](https://github.com/MunifTanjim/argus/commit/db37f38739bc4f5c09cb8d216a47f245f1eb2a32))


### Bug Fixes

* **claude:** keep the session at its prompt after a switch is answered ([b24a5b6](https://github.com/MunifTanjim/argus/commit/b24a5b68c90d9169acc22464263555d1f0d1ed6d))
* **claude:** stay working while subagents run ([9011eb4](https://github.com/MunifTanjim/argus/commit/9011eb49e7fd50f20853e36911e975f72cd6ed31))
* **claude:** subscribe before the transcript exists ([612ac86](https://github.com/MunifTanjim/argus/commit/612ac86a1a31630a92d1b4a1e56c1fabe5b6b4c3))
* **claude:** track subagents and teammates by their turn ends ([12a82cb](https://github.com/MunifTanjim/argus/commit/12a82cb4f115726270c595d35ae56d287709537a))
* **claude:** type prompts held after an interrupt ([5a9e567](https://github.com/MunifTanjim/argus/commit/5a9e5675d37ea95e4ec2db11909fa832b6bebd30))
* harden binary install script ([2cd5c80](https://github.com/MunifTanjim/argus/commit/2cd5c80a4b11258c37ad2817d5fdd0b081c05743))
* **node:** take a mod event's tmux pane from the agent's terminal ([fc270ac](https://github.com/MunifTanjim/argus/commit/fc270aca27e9c439bc03c99dd5a786f49228bd5b))
* **tui:** keep focus in the composer after sending a message ([47cd1e8](https://github.com/MunifTanjim/argus/commit/47cd1e8a3a09892c600eed2113bd1ba8fdf2487b))

## [0.1.5](https://github.com/MunifTanjim/argus/compare/0.1.4...0.1.5) (2026-11-29)


### Features

* **node:** limit reply chain depth ([e4c9188](https://github.com/MunifTanjim/argus/commit/e4c918878e3c7cdcc4800239a79c2e2d9944d150))
* **node:** name pr workspaces after head branch ([f004dbe](https://github.com/MunifTanjim/argus/commit/f004dbe7f9fa359657880a9e97a98906093f8cff))
* track claude workflow runs ([6b6c0c6](https://github.com/MunifTanjim/argus/commit/6b6c0c688618798e3d2e866d15156eb529b99ae0))
* **tui:** add project history tab ([6351286](https://github.com/MunifTanjim/argus/commit/6351286fefc874d21d8044009a6ef39ba2c196f1))
* **tui:** add workspace history tab ([cfeb1ce](https://github.com/MunifTanjim/argus/commit/cfeb1ce04434d4acea6ad9c70b662bc416b13bcc))
* **tui:** open the workspace of a session ([d9a95dc](https://github.com/MunifTanjim/argus/commit/d9a95dc6048eaf620631a70654757c27419fe58a))
* **tui:** scope history folders ([1b61440](https://github.com/MunifTanjim/argus/commit/1b61440d7c31566e180a4e58ed87d049e335d168))
* **tui:** show claude workflow runs ([9cd9aed](https://github.com/MunifTanjim/argus/commit/9cd9aedfe044308685223330ad96ef26dc9f53c7))


### Bug Fixes

* **claude:** find transcript of session resumed elsewhere ([e35d089](https://github.com/MunifTanjim/argus/commit/e35d089c6dcc8a943940c531ef17c9f03393dea1))
* **claude:** show narration blocks as text ([81d86f0](https://github.com/MunifTanjim/argus/commit/81d86f041f0545b6b086f0624cf0509f23e134f7))
* **tui:** go back from a session to a view that lists it ([9cd852a](https://github.com/MunifTanjim/argus/commit/9cd852a429b5f59d333e1a5240a07b89a646cbd3))
* **tui:** link every row of a wrapped url ([e6b3885](https://github.com/MunifTanjim/argus/commit/e6b38854f793e9f416dfcbb356bbce8eef0e7765))
* **tui:** sync scoped history folder and context ([fa50576](https://github.com/MunifTanjim/argus/commit/fa505762904c6305818d95c3c6052b258fbbe726))

## [0.1.4](https://github.com/MunifTanjim/argus/compare/0.1.3...0.1.4) (2026-11-21)


### Features

* **api:** add cbor frames ([ae45431](https://github.com/MunifTanjim/argus/commit/ae45431441ac446de0238de8af36deed8a9fac40))
* **app:** complete agent commands and skills in the prompt ([b1a57db](https://github.com/MunifTanjim/argus/commit/b1a57db029454aade03b69a330b5993d1ca5104c))
* **claude:** hide terminal ui commands from completion ([d1e33bb](https://github.com/MunifTanjim/argus/commit/d1e33bb4b394a87a32795c8bbd0a490c09007ea3))
* **claude:** keep permission requests across restarts and end them on claude's own answer ([d30ed88](https://github.com/MunifTanjim/argus/commit/d30ed88a02ccb02c4e9b6598fa7703075be4c182))
* **claude:** list slash commands through the mod ([4c4c22d](https://github.com/MunifTanjim/argus/commit/4c4c22d8b6b78424088867f0f57800facf22c1aa))
* **claude:** run "!" input in bash mode ([b12abb0](https://github.com/MunifTanjim/argus/commit/b12abb087345026a245aad5e850ada705dc5cb7e))
* **cli:** add argus session commands and the argus-agents skill ([d195009](https://github.com/MunifTanjim/argus/commit/d195009b46eb7b9d2216f539e37e51a362a4bcf4))
* **cli:** add argus stop ([84748ff](https://github.com/MunifTanjim/argus/commit/84748ffbc401911870db2429432666f107c277b5))
* **cli:** add beta upgrade channel ([ae2fd32](https://github.com/MunifTanjim/argus/commit/ae2fd32dbf20c99ec594aa633348a2472c0cd6ed))
* **codex:** complete and run skills and /compact ([2589df7](https://github.com/MunifTanjim/argus/commit/2589df7a2ad585a6a61c9a6a2987e7f2aa45c6fd))
* configure argus with init.lua ([a0ba8c1](https://github.com/MunifTanjim/argus/commit/a0ba8c16dcf91d451acc2257cadf31ca1a7550f4))
* **gateway:** relay channels between two nodes ([068f5cb](https://github.com/MunifTanjim/argus/commit/068f5cb8190b99225bee64cf2e6fb15847fa8505))
* negotiate cbor terminal frames ([c84a11a](https://github.com/MunifTanjim/argus/commit/c84a11a4a8caa54edf1074cefad1bc50ca825425))
* **node:** add session.prompt.complete ([c2b4a13](https://github.com/MunifTanjim/argus/commit/c2b4a13edefc48b33bef9d98d5fe98c6452ffcb8))
* **node:** coalesce terminal output ([e86e924](https://github.com/MunifTanjim/argus/commit/e86e92474b27baf3101709dfa8db8cfd009baae9))
* **node:** keep each claude permission request until it is decided ([f684c7e](https://github.com/MunifTanjim/argus/commit/f684c7e3ac825d1ffff611132f51b35bfa3f5896))
* **node:** log to a size-limited rotating file ([1d58813](https://github.com/MunifTanjim/argus/commit/1d58813b2d74390784dd00c3af3f295cca0de2e6))
* **node:** orchestrate agent sessions across nodes ([8be7ad0](https://github.com/MunifTanjim/argus/commit/8be7ad02f2996b8babd233a522a692874c62d332))
* **node:** orchestrate agent sessions on one node ([451937b](https://github.com/MunifTanjim/argus/commit/451937b35f3de1edd1076cb2330a2ff074b28357))
* **opencode:** complete and run commands and skills ([bbe31c0](https://github.com/MunifTanjim/argus/commit/bbe31c02a4c206c62aba046a4b735e5953d36c23))
* **orch:** add the message and link store ([5af1911](https://github.com/MunifTanjim/argus/commit/5af191159e374be545455db75e48f663407adfb9))
* parse and draw argus messages in every client ([463e9fd](https://github.com/MunifTanjim/argus/commit/463e9fd9919210319e3de397e51a5e1c961c02b0))
* pass the argus session header to mcp calls ([55ba670](https://github.com/MunifTanjim/argus/commit/55ba67074b8d3371b89edfe49f1174be67047bd1))
* **pi:** add pi agent support ([ef1dd13](https://github.com/MunifTanjim/argus/commit/ef1dd135d2716dc7f173d551784356e8a2929e2b))
* **pi:** give pi sessions the argus agent tools ([3c40eaf](https://github.com/MunifTanjim/argus/commit/3c40eafd10082c1e1bad4fdec2a517a6f2ddfb36))
* **pi:** identify pi sessions for agent tools ([9841cbf](https://github.com/MunifTanjim/argus/commit/9841cbf08f21f2c0dce966b74514874bc6e359b9))
* **pi:** keep owned sessions running across node restarts ([b5b8890](https://github.com/MunifTanjim/argus/commit/b5b88906b844aa704f5d267bd8d87443e9d435dd))
* **pi:** list pi commands for beacon sessions ([9dc66a4](https://github.com/MunifTanjim/argus/commit/9dc66a49bb4fc33246e519c81bc88a2d8770fed3))
* **pi:** list pi commands for owned sessions ([6407619](https://github.com/MunifTanjim/argus/commit/64076193bb4291ea5cd1b942071461f730ff14b9))
* **pi:** open the prompt completion menu for pi ([e44cf5d](https://github.com/MunifTanjim/argus/commit/e44cf5dbf32eabcf9ca78ebb75a3d97e85de5fda))
* **pi:** report usage for beacon sessions ([727d387](https://github.com/MunifTanjim/argus/commit/727d38764a6da92d4f74c691ebfe5f96b14baae3))
* **pi:** report usage for owned sessions ([91bedb8](https://github.com/MunifTanjim/argus/commit/91bedb8618c1a93136b43421c01401f579d3b56b))
* **pi:** show foreign sessions through a beacon ([5075417](https://github.com/MunifTanjim/argus/commit/507541796ed99f5532f7306fc64dc9ef1fba1a55))
* report claude session cost ([1376948](https://github.com/MunifTanjim/argus/commit/1376948c23ad3c243da239952580fe41c5cfb893))
* serve argus mcp tools and install them for every agent ([e936819](https://github.com/MunifTanjim/argus/commit/e936819bde4488ec9dcca84e5e08e616f4fac8b6))
* **tui:** add a frame level with no sidebars ([45a6834](https://github.com/MunifTanjim/argus/commit/45a683468ea6e7fbfae3f629da73dd9603b0d1bf))
* **tui:** add a settings screen ([b9230f7](https://github.com/MunifTanjim/argus/commit/b9230f7bfc98bd9b22cfacd13acedd7214d23d15))
* **tui:** color blocked sessions yellow ([df15c86](https://github.com/MunifTanjim/argus/commit/df15c865671a3b08631575a9be4a21df40bb91d2))
* **tui:** complete agent commands and skills in the prompt ([1ae3e87](https://github.com/MunifTanjim/argus/commit/1ae3e877873816cf971578793046863f9fdba0b1))
* **tui:** go back from a session to its workspace ([84d5b75](https://github.com/MunifTanjim/argus/commit/84d5b75f4e8836ddc0a8fc581ad7c8148103b77a))
* **tui:** ignore held modifiers in key sequences ([f846b2b](https://github.com/MunifTanjim/argus/commit/f846b2b2e10af76957a31b1e3747f1809bc9c768))
* **tui:** keep started servers running across tui restarts ([989d752](https://github.com/MunifTanjim/argus/commit/989d7524ca8571f02c40d2ae425613c685132961))
* **tui:** name the pane focus actions ([111e310](https://github.com/MunifTanjim/argus/commit/111e3100c9d6cc3112273d7d5cbdd8fb32d49fc8))
* **tui:** show ctx, tokens and cost in dock ([fbba48c](https://github.com/MunifTanjim/argus/commit/fbba48cb0bbd6f10e403ea3899e8f619a7bd8368))
* **tui:** sort and count blocked sessions ([8c45605](https://github.com/MunifTanjim/argus/commit/8c45605d39e499313c2149a5703091ec2fc5dd55))
* **tui:** stack wide markdown tables into records ([a5d80a9](https://github.com/MunifTanjim/argus/commit/a5d80a911c90313f5a9e0c301904086d3d00ff98))
* **tui:** swap the client while the tui runs ([3051a48](https://github.com/MunifTanjim/argus/commit/3051a4891970436cf47618e183b1606153ad9f39))
* **tui:** uppercase section headers ([e20ba0e](https://github.com/MunifTanjim/argus/commit/e20ba0eb314be7495af9a70506458ac3623a2bcb))
* warn before killing a session that has child sessions ([776830f](https://github.com/MunifTanjim/argus/commit/776830f12e379153f2fc901f8f8e756ab2652ec6))


### Bug Fixes

* adopt the workspace of a session added outside a scan ([96eba59](https://github.com/MunifTanjim/argus/commit/96eba59c766b0b99f8318ea514e14a42df720f2d))
* **claude:** ignore subagent tool hooks for the main session ([90bcf52](https://github.com/MunifTanjim/argus/commit/90bcf527ba07e60500536457d99e6767ad8867a7))
* **claude:** keep the subagent's cwd out of the mod's subagents report ([e08bec1](https://github.com/MunifTanjim/argus/commit/e08bec14843f7740cdae58d205fb9648c8908b63))
* **claude:** name the subagent in the mod's PreToolUse ([c767901](https://github.com/MunifTanjim/argus/commit/c76790138e9e7b4a4a32bde95a8418cc12c666b9))
* **codex:** log a missing app-server daemon at debug ([5c40923](https://github.com/MunifTanjim/argus/commit/5c4092365671a8fa2a86421460622eb870d400bb))
* drop argus session ids from orchestration storage ([492f8bf](https://github.com/MunifTanjim/argus/commit/492f8bfe7ee96a6d8a7341933861da58c98b0922))
* no upgrade for post-tag builds ([a5cc09e](https://github.com/MunifTanjim/argus/commit/a5cc09ecc65296f02439de50530f44044a9b97ea))
* **node:** never move an orchestration link to another session ([c779a5a](https://github.com/MunifTanjim/argus/commit/c779a5a6cb9100f727e4525a19150fc83121f044))
* **node:** wait for new tmux panes to start ([a8d900b](https://github.com/MunifTanjim/argus/commit/a8d900b584190c2826407f47bd09a051a980fbeb))
* **opencode:** age out sessions surfaced by session.updated ([0cac213](https://github.com/MunifTanjim/argus/commit/0cac213190ea599c6dc6a87cec5c2fa0de54c2bf))
* **opencode:** interrupt the running turn when a session is killed ([80deadb](https://github.com/MunifTanjim/argus/commit/80deadb7801d08ba6ae2d95cfe49decbdb123de1))
* queue messages to a spawned child until it is live ([dca8b8c](https://github.com/MunifTanjim/argus/commit/dca8b8ce1c846c9db6a6d741138cdee2dbeebe2b))
* resolve orchestration targets by agent id ([72a5ca1](https://github.com/MunifTanjim/argus/commit/72a5ca1c80ebb80fef9afaade1ee55e6cde7711f))
* run test tmux panes with sh ([c3f9623](https://github.com/MunifTanjim/argus/commit/c3f96239b3a6108dfc7c305f90188ad145198989))
* show synchronized redraws whole in the terminal view ([f21bc71](https://github.com/MunifTanjim/argus/commit/f21bc718b5bee67ae73db329eda4c0768c225884))
* **tmux:** treat no current target as no server ([4ef97c2](https://github.com/MunifTanjim/argus/commit/4ef97c282f7a46e124ba45f3268b0c3078ade73a))
* **tui:** clamp stale transcript scroll before j/k ([4b263e0](https://github.com/MunifTanjim/argus/commit/4b263e01de1fc8c8bee7a160f3850ac62b30358b))
* **tui:** show respond failures ([6778e08](https://github.com/MunifTanjim/argus/commit/6778e08ebe81b6c8d0cb6f8cf3d8e3e3dc513c8c))
* **tui:** show section headers when scrolling up ([55c6b8e](https://github.com/MunifTanjim/argus/commit/55c6b8ed69cb734d791a0bc1abe65ddeacb37d2e))

## [0.1.3](https://github.com/MunifTanjim/argus/compare/0.1.2...0.1.3) (2026-10-18)


### Features

* carry a model choice into agent spawns ([8bdad99](https://github.com/MunifTanjim/argus/commit/8bdad9957843cfd6db414accd97ed2e1cc740ec9))
* **claude:** add the argus claude code mod ([8a5c424](https://github.com/MunifTanjim/argus/commit/8a5c424f3d3064e73cfc4b41261b4b80a724c178))
* **claude:** apply modelinfo events ([eb59825](https://github.com/MunifTanjim/argus/commit/eb59825b5a48e204bac7fc4036f8c3142155afbb))
* **claude:** queue prompts for a busy session ([bed240a](https://github.com/MunifTanjim/argus/commit/bed240a59c22ce62300f2f2e37e59a1b8e1a0e27))
* **claude:** refuse prompts while busy ([2972ba1](https://github.com/MunifTanjim/argus/commit/2972ba1013ad64e638fbc7467c499dc91736550b))
* **claude:** replace settings hooks with the claude code mod ([4ba8a47](https://github.com/MunifTanjim/argus/commit/4ba8a47e0c5b0babe8c7f4c52282b2fa2c8b914e))
* **claude:** report model and effort ([7125de7](https://github.com/MunifTanjim/argus/commit/7125de7c97e5f98b5750615a4fe8ad8e7806023d))
* **claude:** report whether a mod command ran ([0c62084](https://github.com/MunifTanjim/argus/commit/0c6208448afb478e41a91450a87e24f32d73a5f7))
* **claude:** track a session's running shells ([1f75a6b](https://github.com/MunifTanjim/argus/commit/1f75a6ba4ae0cf8fd9c7ec9976bad10dd9dc1eb1))
* **cli:** restart the running argus on upgrade ([59ac639](https://github.com/MunifTanjim/argus/commit/59ac63959285493a9712f704f3d9b1a22fb0bdb0))
* **codex:** spawn on a chosen model ([6f5ab6f](https://github.com/MunifTanjim/argus/commit/6f5ab6fa6e2fa62c11551b1610b61c2c7c0139e3))
* **codex:** track reasoning effort ([3d70231](https://github.com/MunifTanjim/argus/commit/3d7023185896a09094491bccb1497c03c27d0b1c))
* complete spawn directories on the node ([695180f](https://github.com/MunifTanjim/argus/commit/695180faa111b47967532a0749a0808b5ef2afbe))
* filter sidebar sessions by workspace ([12e3b02](https://github.com/MunifTanjim/argus/commit/12e3b0264be732b8caa60faec11c96cee5c4acef))
* honor NO_COLOR and CLICOLOR_FORCE in pretty logs ([e4a3884](https://github.com/MunifTanjim/argus/commit/e4a3884d0fe1802648e8c2089246cfca70dde37e))
* install agent integrations on start ([13882e1](https://github.com/MunifTanjim/argus/commit/13882e1c61c0f295a45d96861907ec1e23587446))
* keep agent-reported model and effort per session ([f85da78](https://github.com/MunifTanjim/argus/commit/f85da78ea8701804b1b126913482734b34b81bd9))
* kill from the sidebar and session lists ([70e89a2](https://github.com/MunifTanjim/argus/commit/70e89a296ecdf0a6de8b0cadbdc91f0c31642264))
* **mod:** report running subagents ([afafce6](https://github.com/MunifTanjim/argus/commit/afafce6de4afee09046a8e3fbea54448b49d661c))
* **node:** add per-agent input policy and the mod bridge ([5fe8bfa](https://github.com/MunifTanjim/argus/commit/5fe8bfa0257a9311f10452cc637dd084970c198d))
* **node:** list an agent's models for spawn ([6f8833b](https://github.com/MunifTanjim/argus/commit/6f8833b602e2d33c7d74dd6f5bfde8f0c2e5248a))
* **opencode:** populate live session summaries ([1e2450f](https://github.com/MunifTanjim/argus/commit/1e2450feeb54dbb2fd99a9e8d582154cf8eeee09))
* **opencode:** spawn on a chosen model ([eae2c49](https://github.com/MunifTanjim/argus/commit/eae2c491cb3f25be6a4c93bee9984b63d3ab604f))
* reject and hide missing directories ([aca99f3](https://github.com/MunifTanjim/argus/commit/aca99f3873d5ade48bfa15ae6cc586eb2b1e0c2c))
* rename sessions through the agent ([acfb2f8](https://github.com/MunifTanjim/argus/commit/acfb2f8d6278eae8f25aa9cd11f4b85809f0e8e2))
* route server methods by node_id ([7490f67](https://github.com/MunifTanjim/argus/commit/7490f674d7f2f05278e0847e0308a5114016754d))
* run the node and the gateway as separate processes ([7192a8a](https://github.com/MunifTanjim/argus/commit/7192a8a61a46a773e792623af7085c16c48c047b))
* run the TUI's server as a managed child process ([78ac225](https://github.com/MunifTanjim/argus/commit/78ac225801ef8a1d6b5793dd0a045cae14eee1a0))
* spawn from the sidebar sessions tab ([54184a4](https://github.com/MunifTanjim/argus/commit/54184a4ed58e2f28e4ffc35fbac0e1f5c7fef178))
* stamp status_since on status changes ([463c96f](https://github.com/MunifTanjim/argus/commit/463c96f4962545f3ff88e6c475dbc0f3a7d13543))
* track a session's running subagents ([04922c6](https://github.com/MunifTanjim/argus/commit/04922c6222a6eb1fa0f0edff9ae30d8bb787aa4f))
* **tui:** add upgrade commands ([d29a628](https://github.com/MunifTanjim/argus/commit/d29a6285aeacdbeab49d71e222a31b9b464f0e2f))
* **tui:** add visual mode to the transcript ([47dd41d](https://github.com/MunifTanjim/argus/commit/47dd41dce616302def44d732889c90f45d014798))
* **tui:** block sending until idle and guard prompt arrival ([a19aafe](https://github.com/MunifTanjim/argus/commit/a19aafe06060717d05330174c1c819954d166041))
* **tui:** copy a transcript card's source ([060965f](https://github.com/MunifTanjim/argus/commit/060965f176079671faf1bb228030bed22d988c99))
* **tui:** copy line selections as their source ([a897ca2](https://github.com/MunifTanjim/argus/commit/a897ca2df143dee44f938cfdf6df0373f967c42c))
* **tui:** filter history projects and sessions ([645708a](https://github.com/MunifTanjim/argus/commit/645708a71403c233fce592dad72250f2a0a3dc9c))
* **tui:** keep the session input always visible ([6800a4b](https://github.com/MunifTanjim/argus/commit/6800a4b555d586a221fe7abd8ab0f0c79e35732f))
* **tui:** let the transcript span the full width ([4ebf015](https://github.com/MunifTanjim/argus/commit/4ebf015246351778ba82e67c25f70aebf81b103d))
* **tui:** pick a model when spawning ([c6916d2](https://github.com/MunifTanjim/argus/commit/c6916d2bf079798dad1a2d4f3da4de37d6a29e99))
* **tui:** queue prompts for a busy session ([77a096f](https://github.com/MunifTanjim/argus/commit/77a096fa9e2fc1e52d5594c90c2fcdb50bd008ce))
* **tui:** refresh sessions from sidebar and workspace ([c572e75](https://github.com/MunifTanjim/argus/commit/c572e750c08173f88283a2b7b5819d4353fc32d3))
* **tui:** select transcript text with the mouse ([223f019](https://github.com/MunifTanjim/argus/commit/223f01984c717a5cd7bcbf3b43c3186e002818fc))
* **tui:** show a session's running shells ([2cff4f4](https://github.com/MunifTanjim/argus/commit/2cff4f4f57c298f4a24035428ae8d9fd8ed29298))
* **tui:** show activity and model on the input rules ([3ac9f46](https://github.com/MunifTanjim/argus/commit/3ac9f46f606f709f4767521ce36d7ec8da65c8a8))
* **tui:** show running subagents on the input ([da87a52](https://github.com/MunifTanjim/argus/commit/da87a523a2756419f147e8d9bfa2a713adb2420b))
* **tui:** spawn flow keys and directory filter ([1ced70c](https://github.com/MunifTanjim/argus/commit/1ced70c34110fb2bed69fb031af1b543cedca4fd))
* upgrade and restart argus in place ([fbdc18d](https://github.com/MunifTanjim/argus/commit/fbdc18d2a0d9d1dc0439654a53923a1705b09872))


### Bug Fixes

* **claude:** show queued peer messages ([a74705b](https://github.com/MunifTanjim/argus/commit/a74705b39f0db10151ea7d5bd5066ecfd7fd717a))
* **node:** follow a session to its new transcript file ([5a00c99](https://github.com/MunifTanjim/argus/commit/5a00c99613510e5e1806f41ed15a1c665a12738e))
* **node:** rekey legacy plain projects ([1d765a8](https://github.com/MunifTanjim/argus/commit/1d765a8810a93c2b29d7bbf68d4b02dca03a520b))
* **tui:** even out side margins ([8719a40](https://github.com/MunifTanjim/argus/commit/8719a40d4160a2e51a62a0159fc862ff238f9b22))
* **tui:** gray out selection indicators in an unfocused main pane ([2c713f1](https://github.com/MunifTanjim/argus/commit/2c713f1e0c833f0d40f4b42c0b338c9700ffadaf))
* **tui:** keep sidebar cursor on the open session ([d25605d](https://github.com/MunifTanjim/argus/commit/d25605d719f5cbfc0a687a6cb58e105ec61eea55))
* **tui:** move by word with ctrl+arrows in prompt inputs ([2542e3e](https://github.com/MunifTanjim/argus/commit/2542e3eb36f3c0683665a284bd03b67b591b4af7))
* **tui:** resubscribe transcript on node return ([18c2fd7](https://github.com/MunifTanjim/argus/commit/18c2fd7b02e09ec7a736cc54c157cc2fe4bd5553))

## [0.1.2](https://github.com/MunifTanjim/argus/compare/0.1.1...0.1.2) (2026-10-11)


### Features

* add workspace terminals ([fb72753](https://github.com/MunifTanjim/argus/commit/fb72753be5b24cdb06a47c6eb7997013038d204d))
* **antigravity:** fold transcript into flat entries ([00c5ebc](https://github.com/MunifTanjim/argus/commit/00c5ebc27c99f72149d078507cec364af658c72d))
* **app:** group sessions by dimension ([ee5933d](https://github.com/MunifTanjim/argus/commit/ee5933d029eeaec7f63d6d4a960941e41afb6059))
* **claude:** fold transcript into flat entries ([d4422bb](https://github.com/MunifTanjim/argus/commit/d4422bbca6459e2334a3c9b1d3d445be1b0b7030))
* **cli:** structured project and workspace output with --json ([b5047fb](https://github.com/MunifTanjim/argus/commit/b5047fbc5150f88e51f22d552e9d51f57f2f083e))
* **codex:** fold rollout into flat entries ([18b8a86](https://github.com/MunifTanjim/argus/commit/18b8a863388dc6bcb5595b7522f58fb695a7be34))
* **codex:** match codex question answering ([8926430](https://github.com/MunifTanjim/argus/commit/8926430f152947bcc392fa37720b13e444c332fd))
* **codex:** render codex tools ([e3ff185](https://github.com/MunifTanjim/argus/commit/e3ff185196142c14ef269a6aae018216d82c9aa0))
* **codex:** render v2 agent and clock tools ([c24f68e](https://github.com/MunifTanjim/argus/commit/c24f68e482aa71943801b2893e3246361040ef1f))
* **codex:** run codex over the app-server daemon ([3bf0796](https://github.com/MunifTanjim/argus/commit/3bf079649bfdf670d2ec694856f2237f6277a5a2))
* flat entry model ([47d2366](https://github.com/MunifTanjim/argus/commit/47d2366234dbe85f011d6c71393230cd0a8a4af2))
* **node:** ship transcript entries ([49b38cc](https://github.com/MunifTanjim/argus/commit/49b38cc1166482f51d4719bd3df2c0c36e89f879))
* **opencode:** fold messages into flat entries ([e41e814](https://github.com/MunifTanjim/argus/commit/e41e814b04e3a6b2f0b1232efe2ba36c47878c40))
* **opencode:** footer tokens and duration ([d4929bc](https://github.com/MunifTanjim/argus/commit/d4929bc3b9e94476bac3e5e770382aa4e9ba9d75))
* **opencode:** surface provider errors ([8dc6f74](https://github.com/MunifTanjim/argus/commit/8dc6f74500a9943ebc98a1b22142d8c5b0ba233c))
* **tui:** add tui.verbose-transcript config ([2a66e89](https://github.com/MunifTanjim/argus/commit/2a66e8949b8962e8a9bd897e9107d643c56c8fb3))
* **tui:** add workspace tabs and top-bar headers ([dfee525](https://github.com/MunifTanjim/argus/commit/dfee525d281cd64cc6f57e25f4d7bccfd33de7b0))
* **tui:** fold thinking and tool runs into summaries ([c2daaa9](https://github.com/MunifTanjim/argus/commit/c2daaa99a58562f80039bad0a8440abd50344cef))
* **tui:** group sessions by dimension ([9337339](https://github.com/MunifTanjim/argus/commit/93373391b515fe8f1c7f49a741dc7208b0f453f4))
* **tui:** keymap descs ([8187b87](https://github.com/MunifTanjim/argus/commit/8187b8795f3b8200ccc6189ad6fabbef63ba07d9))
* **tui:** move focus with ctrl-w arrows and scroll full pages ([fe13eb8](https://github.com/MunifTanjim/argus/commit/fe13eb8e2b87efd314e04379e8ac037ab49ac7ef))
* **tui:** render transcript as a flat entry stream ([109e3a7](https://github.com/MunifTanjim/argus/commit/109e3a750523991020f33b28d02236c8da8f1b9a))
* **tui:** sessions tab in left sidebar ([3708e87](https://github.com/MunifTanjim/argus/commit/3708e87f1b9b48402f410d894994636a3727fe55))
* **tui:** vim-style keymaps with a default keymap ([ae39824](https://github.com/MunifTanjim/argus/commit/ae398246c699d8a41bb3de5a4f928bd8ef517d0f))


### Bug Fixes

* **claude:** keep turn open while text awaits its tool call ([abfe758](https://github.com/MunifTanjim/argus/commit/abfe75861eff3271fb5d1dee8523232885f4b08a))
* **claude:** mark quoted question answers ([be03b7c](https://github.com/MunifTanjim/argus/commit/be03b7cbffe58f89dda79b609d2c1827e45f547b))
* **claude:** show prompts queued while the agent is busy ([92605b8](https://github.com/MunifTanjim/argus/commit/92605b86c75e35e20b541cfaac60b8eb1ecaae48))
* **claude:** show subagent reports and peer messages ([7903796](https://github.com/MunifTanjim/argus/commit/7903796278206336fea1a23f64b589b856279eaa))
* **claude:** sum turn output tokens across api calls ([8c18411](https://github.com/MunifTanjim/argus/commit/8c18411c08156e98369ef9a5c6ad5c9361f73e19))
* **client:** route early transcript unsubscribe ([92359f3](https://github.com/MunifTanjim/argus/commit/92359f3134ee3df93f76a9a84372d1515b1c91bc))
* **node:** close dropped relay channels ([76cd219](https://github.com/MunifTanjim/argus/commit/76cd219b56de0d22ecb05f94a69612e6ea2b213a))
* **node:** notify on project edits ([07a4355](https://github.com/MunifTanjim/argus/commit/07a43550101b6f3e7c86b7bd29d9a73888f8b14a))
* **node:** show right session in live terminal view ([17d6676](https://github.com/MunifTanjim/argus/commit/17d66765c00c4a938fea992d8fe1fa27292102df))
* **tui:** drop expansion state on /clear ([bf0176f](https://github.com/MunifTanjim/argus/commit/bf0176fa29b4cd03571c7efa335219b4a96053b7))
* **tui:** keep cursor index when its row disappears ([f11cfb1](https://github.com/MunifTanjim/argus/commit/f11cfb1cb1e2c26e2dd6069dddb2e55fc07ae401))
* **tui:** move list cursor before scrolling the view ([1e10af2](https://github.com/MunifTanjim/argus/commit/1e10af2c5867e59d75135bc072237483b2acb7e9))
* **tui:** move wheel like j/k ([2dbbfe8](https://github.com/MunifTanjim/argus/commit/2dbbfe8cc739976e2df7c4e8f8b6a5a18da8b33c))
* **tui:** reload projects on notify only ([6dfdf40](https://github.com/MunifTanjim/argus/commit/6dfdf403183757cc52b8da45ab73d93c56f22ee3))


### Performance Improvements

* **claude:** decode message content once per line ([961e114](https://github.com/MunifTanjim/argus/commit/961e1147f19fd58f720b8eea68211b2a95ede4d4))
* **node:** keep folded transcripts between subscribes ([b5a565d](https://github.com/MunifTanjim/argus/commit/b5a565d82817372e579cd7ead5181971b861babb))

## [0.1.1](https://github.com/MunifTanjim/argus/compare/0.1.0...0.1.1) (2026-10-03)


### Features

* **app:** add system voice provider ([6d057cb](https://github.com/MunifTanjim/argus/commit/6d057cb4a6082fad22980de24b9561de44059928))
* **app:** add voice input using openrouter transcription ([fbbf6cb](https://github.com/MunifTanjim/argus/commit/fbbf6cbea2359919792fc856d05a91a0f8069464))
* **app:** add voice provider settings and improve recording ux ([276abf5](https://github.com/MunifTanjim/argus/commit/276abf5e4d7fe741a671f3d2f6a56514f37cb187))
* **e2ee:** advertise node lock_disabled in the roster ([6ee9b79](https://github.com/MunifTanjim/argus/commit/6ee9b79358e6a2383dae246544fbcd9efe0d5b8e))
* **gateway:** relay unknown node capabilities ([f60851e](https://github.com/MunifTanjim/argus/commit/f60851e15e1ed7eeefe11de847f352f14e3b3c65))
* **node:** add host info and wakelock ([741f6d2](https://github.com/MunifTanjim/argus/commit/741f6d23d28a287eb423fbc02007378a3520b38b))
* **node:** add persistent terminals ([ea6557f](https://github.com/MunifTanjim/argus/commit/ea6557fb27634559e76ea4b22a0508c03b32caaa))
* **tui:** add a right-click menu ([8a07a4b](https://github.com/MunifTanjim/argus/commit/8a07a4b2df3ec47bc2836eebbec5b808c464bb88))
* **tui:** add close buttons ([15fea07](https://github.com/MunifTanjim/argus/commit/15fea07871a63006c5b519613701e02224dada0d))
* **tui:** add hover popup ([1cb0e8c](https://github.com/MunifTanjim/argus/commit/1cb0e8ce7e833727b9090a2062e04f068cf075cc))
* **tui:** add mouse support ([8e95ab1](https://github.com/MunifTanjim/argus/commit/8e95ab1f72cfef55d76eca031acd366ab11d2851))
* **tui:** add sidebar toggle icons ([90b094f](https://github.com/MunifTanjim/argus/commit/90b094fbd4c41e46749aaf47f49fce7ceab553f2))
* **tui:** add terminals to Home and the node pane ([8edeb6f](https://github.com/MunifTanjim/argus/commit/8edeb6fa82aed73662195df907515804c8ed495f))
* **tui:** add tui.mouse and the toggle mouse command ([6e800eb](https://github.com/MunifTanjim/argus/commit/6e800eb7429445cc43d59b48e9309e5936d3f1f7))
* **tui:** always show the node row ([589effb](https://github.com/MunifTanjim/argus/commit/589effb2b756f84516aa20adfe45d77f568095bb))
* **tui:** capitalize Argus, cycle title icon ([d2c7e99](https://github.com/MunifTanjim/argus/commit/d2c7e9961be25df112d29c1f4fabcb9457eae6a5))
* **tui:** coalesce mouse wheel and throttle motion ([b584d43](https://github.com/MunifTanjim/argus/commit/b584d43aadc0d9f3edd7b80845955f01de438c0b))
* **tui:** rank palette results by kind and exact match ([50624b7](https://github.com/MunifTanjim/argus/commit/50624b7b5cc02907e5f6addebbec6097ec70620f))
* **tui:** route terminal methods across nodes ([cb8188c](https://github.com/MunifTanjim/argus/commit/cb8188cc70314782d9fe1c4a5abaf696947e26d0))
* **tui:** show host info and wakelock ([472a516](https://github.com/MunifTanjim/argus/commit/472a51620ccf80ae55e67df2a1e55da1b91533f1))
* **tui:** toggle cards by chevron click ([2ad5306](https://github.com/MunifTanjim/argus/commit/2ad5306c3f309750ea8277df7403f50577b3b8bb))
* **tui:** update icons ([8820767](https://github.com/MunifTanjim/argus/commit/8820767b52dc03eaa4b6154900a84a396b31690f))


### Bug Fixes

* **e2ee:** open no node channels while this device is unauthorized ([6bc772c](https://github.com/MunifTanjim/argus/commit/6bc772cbda547dc3c1df650fefc44a66c69f7c92))
* **tui:** fit live screen to layout ([b61b001](https://github.com/MunifTanjim/argus/commit/b61b001a588e8b956537f4d94629ecca2480f95b))

## [0.1.0](https://github.com/MunifTanjim/argus/compare/0.0.17...0.1.0) (2026-10-01)


### Features

* add project and workspace registry ([912c252](https://github.com/MunifTanjim/argus/commit/912c252bcb3ab66fe0b95e40403d416af8a45393))
* add projects screen to manage projects and workspaces ([66a86b3](https://github.com/MunifTanjim/argus/commit/66a86b36b957bc41922e7dbdbfe23f3d19090de7))
* **cli:** add project and workspace commands ([b643195](https://github.com/MunifTanjim/argus/commit/b643195aebbf8807e84721cef7fc17bbc6514fa6))
* configure tui keymaps in vim notation ([728cdb5](https://github.com/MunifTanjim/argus/commit/728cdb53a942d9eddcaf9503dfc29b95de5d10e8))
* create workspaces from a branch, pr, or issue ([93ef296](https://github.com/MunifTanjim/argus/commit/93ef2967f761f037f8965017aab817b1c433ff62))
* forget a project ([87149cf](https://github.com/MunifTanjim/argus/commit/87149cf4b0eb578e1bb4306d3324eabead78e370))
* **node:** bound automatic adoption with workspace.auto-adopt-dirs ([7ae7741](https://github.com/MunifTanjim/argus/commit/7ae77415a1e20ec2eed0afd84727f037820f9100))
* **node:** copy .worktreeinclude files into new workspaces ([fb44c3e](https://github.com/MunifTanjim/argus/commit/fb44c3ecbfac56c502062e5aee42e1cf00a3fb6b))
* refuse to remove a busy workspace ([b78a948](https://github.com/MunifTanjim/argus/commit/b78a94804c25e4a3a02611efa10229c45742a50a))
* run workspace setup and teardown scripts ([9337ab3](https://github.com/MunifTanjim/argus/commit/9337ab3c1586da6c0aea1be96053b61ab2c6c4b8))
* show workspace target and spawn location ([8b330ca](https://github.com/MunifTanjim/argus/commit/8b330cadde60f19efe3aa422c61d8fd963a41f43))
* **tui:** add a command line ([f1c25af](https://github.com/MunifTanjim/argus/commit/f1c25afb74c8d0d487ee4fcc01034080bb403e2c))
* **tui:** add a command palette ([2d61882](https://github.com/MunifTanjim/argus/commit/2d618829dc7d5af3b72232993716e29e88c8ff0f))
* **tui:** add workspace sidebar with files, changes, and commits ([54f5484](https://github.com/MunifTanjim/argus/commit/54f54849baddcc1d549b014db5c3df067bbad936))
* **tui:** filter the session lists ([3fee2a9](https://github.com/MunifTanjim/argus/commit/3fee2a97a1dda203a02dc073255282040d1e4a8d))
* **tui:** make the projects tree the root screen ([ee3a98d](https://github.com/MunifTanjim/argus/commit/ee3a98dc575aa132763e71ac0ff52ec814c5877a))
* **tui:** pass mouse wheel to programs in the live terminal ([11d64fb](https://github.com/MunifTanjim/argus/commit/11d64fb384e3034fbe43355c0d18ae8a8ebd712e))
* **tui:** refresh the changes view in place ([5235d6c](https://github.com/MunifTanjim/argus/commit/5235d6c097f29eaf86cfca556867a73f246b98fd))
* **tui:** remember the view per workspace ([2f77c2d](https://github.com/MunifTanjim/argus/commit/2f77c2db1400af233898baa1ed7c62b9b6c09370))
* **tui:** search commands in the palette ([00453b8](https://github.com/MunifTanjim/argus/commit/00453b8126e27d40a41745a39a8ba8e15ac74032))
* **tui:** spawn sessions from home and project rows ([48e821d](https://github.com/MunifTanjim/argus/commit/48e821d3a883821519497587c017e2608809aebb))
* **tui:** toggle session lists to active sessions ([1a83a10](https://github.com/MunifTanjim/argus/commit/1a83a10a4c708f11e5d3aba8e24ce8f0e100140b))
* **tui:** trim footer hints ([d3adbd5](https://github.com/MunifTanjim/argus/commit/d3adbd54aaf993b06141fbcf2372407c2d416e62))
* **tui:** unify tree and spawn keys ([dfffb96](https://github.com/MunifTanjim/argus/commit/dfffb961b935ae5809a290145b049f5bcdf2e53d))


### Bug Fixes

* explain git and gh failures ([35fa7d1](https://github.com/MunifTanjim/argus/commit/35fa7d160640ad9613e4fe89b22c9ed2b3b23e4e))
* keep projects whose git probe fails ([3398c7c](https://github.com/MunifTanjim/argus/commit/3398c7c3e99e330fca98eb151f490b7b8f25f8b1))
* **tui:** flash a failed kill ([baf54d1](https://github.com/MunifTanjim/argus/commit/baf54d1db9b745eb5af7884207898ffca90f51af))
* **tui:** send alt with named keys to the live terminal ([5603c0b](https://github.com/MunifTanjim/argus/commit/5603c0b3c82c1ffe23c621dc0a9683281c1cdc98))


### Performance Improvements

* **tui:** cache rendered transcript cards ([4f0a919](https://github.com/MunifTanjim/argus/commit/4f0a9194008a583c1b5d7d83ba199a4ca969bcdf))

## [0.0.17](https://github.com/MunifTanjim/argus/compare/0.0.16...0.0.17) (2026-09-21)


### Features

* **cli:** add --detach flag to spawn command ([4cbda9d](https://github.com/MunifTanjim/argus/commit/4cbda9d2b898cfe330f332e08223200384a6fb91))


### Bug Fixes

* **opencode:** reconcile pending prompts properly ([cff3743](https://github.com/MunifTanjim/argus/commit/cff37430d25b048a828d8cf284cfb0a094b49be5))
* **opencode:** spawn sessions over the service api ([3bf64de](https://github.com/MunifTanjim/argus/commit/3bf64de9b029a7ad662c0dead2777e12ed38bbe6))

## [0.0.16](https://github.com/MunifTanjim/argus/compare/0.0.15...0.0.16) (2026-09-20)


### Features

* **node:** support HTTP-service agents ([e0be88d](https://github.com/MunifTanjim/argus/commit/e0be88d111f280123845d5395bd9b63b999ad77e))
* **opencode:** add the OpenCode adapter ([2e327d3](https://github.com/MunifTanjim/argus/commit/2e327d3a93e355d9bd6aa04476bf4f992a55d264))
* **tui:** persist unsent idle reply drafts per session ([e0ffa35](https://github.com/MunifTanjim/argus/commit/e0ffa35def2f623f0bb08f90c9e1497776ffea7d))
* **tui:** render and drive OpenCode sessions ([d5604c2](https://github.com/MunifTanjim/argus/commit/d5604c2b26c1644d9d8b9da9684cd0e5be4a802e))


### Bug Fixes

* **claude:** drop duplicate session after /clear on compacted session ([6f76e86](https://github.com/MunifTanjim/argus/commit/6f76e869c686d9bd92f63c5a1e1637579466127c))
* **claude:** follow compaction to the parked job's session id in discovery ([7028a53](https://github.com/MunifTanjim/argus/commit/7028a537d3cc1dd078ae2ae1d4b03ed22fc9f479))

## [0.0.15](https://github.com/MunifTanjim/argus/compare/0.0.14...0.0.15) (2026-09-18)


### Features

* **claude:** mark session idle when user interrupts the turn ([7bbef33](https://github.com/MunifTanjim/argus/commit/7bbef339e230e22d81c741fdf87a0494e7317573))
* **cli:** support shell completion install for bash ([729bd1b](https://github.com/MunifTanjim/argus/commit/729bd1bc9bbdf1f93c8fb5623706808877b6a4de))
* interrupt the turn when an AskUserQuestion is cancelled ([16d4fdf](https://github.com/MunifTanjim/argus/commit/16d4fdfe4bfda857eefd4021cec16fdc37bdc97f))
* **tui:** use charmbracelet textarea for the spawn prompt field ([b74ff4a](https://github.com/MunifTanjim/argus/commit/b74ff4af7dca91bd749cbe44b8f6933c960ae97f))
* **tui:** use charmbracelet textinput for the question custom answer ([61482c8](https://github.com/MunifTanjim/argus/commit/61482c8a81817447fbe3ab8aee26910a49feba17))
* **tui:** use charmbracelet textinput for the redact secret field ([eb1c4fa](https://github.com/MunifTanjim/argus/commit/eb1c4fac0792268502808208b65a85f9b73f36e3))
* **tui:** use charmbracelet textinput for the spawn path field ([ca3c209](https://github.com/MunifTanjim/argus/commit/ca3c209083b0666961daeb2c15a9affaac5a499e))
* **tui:** use charmbracelet textinput/area for the deny reason and idle reply ([f3e2136](https://github.com/MunifTanjim/argus/commit/f3e21362485d8ac36c06e10fbc4640d0ef382eec))


### Bug Fixes

* **cli:** accept pasted text in the gateway fields ([21e5213](https://github.com/MunifTanjim/argus/commit/21e5213a3ada4307a111fb6ea7d0d8f4a6b32002))
* **tui:** accept pasted text in the new session flow ([7c72e7f](https://github.com/MunifTanjim/argus/commit/7c72e7f27c7464ae895138c9bd07b3fca6887550))

## [0.0.14](https://github.com/MunifTanjim/argus/compare/0.0.13...0.0.14) (2026-09-15)


### Features

* add per-device pause for push notifications ([e5adcef](https://github.com/MunifTanjim/argus/commit/e5adcef6a0901e7b67cfa1de93288e76323b1a75))
* **app:** support pushport fcm for push notification ([686f009](https://github.com/MunifTanjim/argus/commit/686f00935530e5fbbabcb0c3f291a3e041881652))
* support pushport fcm ([0d6982a](https://github.com/MunifTanjim/argus/commit/0d6982a7a335ff48bf34001c8c9539750875d4a2))

## [0.0.13](https://github.com/MunifTanjim/argus/compare/0.0.12...0.0.13) (2026-09-10)


### Features

* **cli:** add lock init/sign/revoke-device/add-signer/remove-signer/disable commands ([ca251be](https://github.com/MunifTanjim/argus/commit/ca251be7f60494193997ffde68a99698865c15aa))
* **cli:** add lock pin/unpin/local-disable/status/log commands ([8268838](https://github.com/MunifTanjim/argus/commit/82688380bcc9f209d7b11f86e738cc999bd5cea8))
* **cli:** add the lock revoke-signer co-signing ceremony command ([7a7c8a0](https://github.com/MunifTanjim/argus/commit/7a7c8a0b5ff3aed134e559a59c6405564e8eca67))
* **cli:** resolve trust-log pins at startup and use the locked client when pinned ([78b537a](https://github.com/MunifTanjim/argus/commit/78b537a30a9a3f57e3a1269683ded4eaa6acd0b7))
* **cli:** select transport by e2ee flag and wire the e2e client ([3296355](https://github.com/MunifTanjim/argus/commit/329635575e9cee3c91ffbd8fb2df0f986e94dfe8))
* **e2ee:** add atomicfile, keyfmt, and keyfile leaf packages ([bb7eae6](https://github.com/MunifTanjim/argus/commit/bb7eae6eb1b53b911f98606c6ef95405a12d49bd))
* **e2ee:** add lock.genesis and trust-log push/changed api params ([68c8590](https://github.com/MunifTanjim/argus/commit/68c859011a153fcf41194c6968fd9991210ce463))
* **e2ee:** add Noise session and identity package ([311872a](https://github.com/MunifTanjim/argus/commit/311872a01b53452ded6a55b7b81cea177d1deb43))
* **e2ee:** add relay transport surface, e2ee flag, and node identify tip ([b2d4f3f](https://github.com/MunifTanjim/argus/commit/b2d4f3fce7c00244426dd6c988279bbf05071e7d))
* **e2ee:** add the blind-relay encrypt/deliver primitives and push.deliver api ([239161c](https://github.com/MunifTanjim/argus/commit/239161c63d09cd2095718edc46544f2a3b65c92f))
* **e2ee:** add the e2e client with authenticated tip cross-check ([5040433](https://github.com/MunifTanjim/argus/commit/504043389a0972aeb45e3e4d22a5757b20b3143b))
* **e2ee:** add trustlog and trustpin packages ([b1ca529](https://github.com/MunifTanjim/argus/commit/b1ca52955e7644eeeb4dd911f702be8a19cfeb22))
* **e2ee:** encode the trust fingerprint as a full-hash BIP39 mnemonic ([cc58c79](https://github.com/MunifTanjim/argus/commit/cc58c79d6113ae26f7ab0da8cad5f9dbbe00f3e8))
* **e2ee:** warn on sustained channel decrypt failures (nonce-desync wedge tripwire) ([86e5b75](https://github.com/MunifTanjim/argus/commit/86e5b7514c22da4b37b0e7897be21064cf350e40))
* **gateway:** add push.deliver handler on the blind path ([0972dfb](https://github.com/MunifTanjim/argus/commit/0972dfb8db6c27ead24db0f554a9515fb5e593e3))
* **gateway:** nudge clients on a trust-log change ([0e11f78](https://github.com/MunifTanjim/argus/commit/0e11f78e3928fdba6a621af0dfe57788fa6eae76))
* **gateway:** serve blind trust-log sync/push and changed fan-out ([cfceff1](https://github.com/MunifTanjim/argus/commit/cfceff1c7e8e107ac77128d456ea99ce01fa82ef))
* **node:** add AdoptPin/DropPin recovery and the local-disable escape hatch ([ee153d9](https://github.com/MunifTanjim/argus/commit/ee153d9a342d3f60154ea65bd6bd632b3cc4f787))
* **node:** add the push store, StartPush watch, and blind uplink deliverer ([625e079](https://github.com/MunifTanjim/argus/commit/625e0798ce3dddc5d31f1ea8bac44812fe29a7bd))
* **node:** add the relay responder and expose the resolved tip on identify ([8b830e9](https://github.com/MunifTanjim/argus/commit/8b830e9942b41a4de8161a3dd7acc9b13b22cd38))
* **node:** add the revoke-signer co-signing ceremony handlers ([2820a1b](https://github.com/MunifTanjim/argus/commit/2820a1b002b72e222e94ee17a07c6690d3bd69d7))
* **node:** add the signer key and lock init/sign/revoke/add-signer/remove-signer/disable handlers ([a220361](https://github.com/MunifTanjim/argus/commit/a2203613b050b752debd9bc0fb953f95718e0490))
* **node:** carry the signer public key on node identify ([0eafcaa](https://github.com/MunifTanjim/argus/commit/0eafcaa1f0cf11974199ce3ea99a01a2ebdbcaba))
* **node:** quarantine on an unverifiable chain and close now-unauthorized channels ([8bb90ca](https://github.com/MunifTanjim/argus/commit/8bb90ca971ccd5b9b459f1f135bf5e93ef7f1822))
* **node:** serve lock pin/unpin/local-disable/status/log and filter lock.* from co-located gateways ([76b65a3](https://github.com/MunifTanjim/argus/commit/76b65a3bc0cbe0b077104f1f31aba7bde1511fe0))
* **node:** sync the trust log and enable authorized-device gating (no beacon/quarantine) ([6cfec25](https://github.com/MunifTanjim/argus/commit/6cfec25ca6d8ff87a8a2d60a75f05f726bf4cc82))
* **tui:** surface locked-mode quarantine state ([36af60f](https://github.com/MunifTanjim/argus/commit/36af60f3a0db0ee2719337f2664bd93f2434a5f1))


### Bug Fixes

* **claude:** echo updatedInput only for interaction-requiring tool allows ([9d5a434](https://github.com/MunifTanjim/argus/commit/9d5a434f833169ffeb0344a277624b1dfebd34ca))
* **gateway:** store hashed tokens at rest, never the raw secret ([93380ce](https://github.com/MunifTanjim/argus/commit/93380ce3cb2179ebcdb3b77c6607584d151f9cb8))
* **node:** inject a fallback TERM for headless attach and force UTF-8 with -u ([a38884b](https://github.com/MunifTanjim/argus/commit/a38884b011efbe5f3bc34e2cc4699cb8552f644c))
* **node:** suppress re-creating a session during its own exit hook ([1b47ab1](https://github.com/MunifTanjim/argus/commit/1b47ab1c81ac3afc586ece4f83bd82303ca867dc))

## [0.0.12](https://github.com/MunifTanjim/argus/compare/0.0.11...0.0.12) (2026-08-08)


### Features

* **claude:** add claude 5 to 1M context models ([71658af](https://github.com/MunifTanjim/argus/commit/71658afe782539ebee2b8d2c1663dcc1dab9d99c))


### Bug Fixes

* **claude:** key tasks/teams dirs by session_id ([858b458](https://github.com/MunifTanjim/argus/commit/858b4581328b39be1101000ff7e69bd40169596d))
* **claude:** resolve correct tasks and teams dir for a session ([5102e15](https://github.com/MunifTanjim/argus/commit/5102e15282207555edb29a853c3c503fa6b3c606))
* compare current version before upgrade ([f56a384](https://github.com/MunifTanjim/argus/commit/f56a3843f3f5499ca9bb37ad7f1e538e99094d60))
* report public url for cloudflare remote tunnel ([385a1ec](https://github.com/MunifTanjim/argus/commit/385a1ec8508e7cb5961bc5e5253e7006eb5eb18b))

## [0.0.11](https://github.com/MunifTanjim/argus/compare/0.0.10...0.0.11) (2026-07-21)


### Features

* add ngrok tunnel provider ([9714570](https://github.com/MunifTanjim/argus/commit/9714570255b0e9e81fe6dde43f192861bce35c9a))
* **app:** add --mode flag for standalone gateway ([7e41a17](https://github.com/MunifTanjim/argus/commit/7e41a17a46fab6882acc82a07d17fcbaa695113b))
* **app:** show claude session tasks ([b96fc67](https://github.com/MunifTanjim/argus/commit/b96fc6764d0c0826387b17a27f73acd9050f0c48))
* **app:** support reviewing code changes for a session ([f367f5f](https://github.com/MunifTanjim/argus/commit/f367f5f26e32731b6c6fa9bee837d22b2136ee74))


### Bug Fixes

* fail fast if cloudflare tunnel creds missing ([62be8e1](https://github.com/MunifTanjim/argus/commit/62be8e116d7acf12534e67107b3b77c85694d03c))

## [0.0.10](https://github.com/MunifTanjim/argus/compare/0.0.9...0.0.10) (2026-07-13)


### Features

* **app:** render plan and web tool results as markdown ([58c09d0](https://github.com/MunifTanjim/argus/commit/58c09d01ec226380034ea85c68825fb7c09952f5))
* **app:** resume sessions from history ([dbdbe39](https://github.com/MunifTanjim/argus/commit/dbdbe398d1053575ec73f5dbe7c607b5d5bbee92))
* **app:** show claude session name in ui and notifications ([35fe48f](https://github.com/MunifTanjim/argus/commit/35fe48f26a3a6b6b83055410120f3c4c974d95a8))
* **cmd:** serve a gateway from the ephemeral node when a token is set ([475dd31](https://github.com/MunifTanjim/argus/commit/475dd31b68234d9b9ec1ec040d6195228ff51a9f))
* install and upgrade without requiring gh ([2978895](https://github.com/MunifTanjim/argus/commit/2978895310dc2503a26c1c90acc70c6b0aa8ce6c))
* render skill load as user chunk item ([e0bd426](https://github.com/MunifTanjim/argus/commit/e0bd426c34eb2059ee7a97f9d8c2b8417d754557))
* resume sessions from history ([3061142](https://github.com/MunifTanjim/argus/commit/3061142cb21fb65e06d53ed747eb7a41777ad522))
* show current git branch in session view ([b144e70](https://github.com/MunifTanjim/argus/commit/b144e70243ba83cd8a2dbdd3c22d16f252a1e539))
* **tui:** add support for session export and view ([38e79a8](https://github.com/MunifTanjim/argus/commit/38e79a86070115f3fcd91d9853b24a4d79c6ec55))
* **tui:** resume sessions from history ([3f80c6c](https://github.com/MunifTanjim/argus/commit/3f80c6c524b29dfd2319cbb98d46673cfdd637ee))
* **tui:** revamp empty sessions list ([423b4f3](https://github.com/MunifTanjim/argus/commit/423b4f33422475a92f302e2c402b7f20371ebb01))
* **tui:** support redacting secret from exported session ([032d14b](https://github.com/MunifTanjim/argus/commit/032d14b2363b50941d669043bd9bd4c1c8dd7a8b))


### Bug Fixes

* **claude:** surface sessions stuck at startup prompt ([99f0318](https://github.com/MunifTanjim/argus/commit/99f03189a70fe55f29f554635864fd2fadd5a44d))
* encode modified cursor & nav keys in virtual terminal ([ff6b2f1](https://github.com/MunifTanjim/argus/commit/ff6b2f14e7eb9844f86827e5b5c5a08daa3e42c2))
* prevent live screen for session on same tmux window ([345c2db](https://github.com/MunifTanjim/argus/commit/345c2dbf56f4770da4ed4cca30cba8ca9d4a31f3))
* scope live screen guard to tui tmux window ([175bfb1](https://github.com/MunifTanjim/argus/commit/175bfb19b942ae5d92cf0b1383945f762f122cda))
* tolerate transient tmux server-exit on private sockets ([0a90343](https://github.com/MunifTanjim/argus/commit/0a9034336072a192cec4f9e0a0491024d670ab24))
* **tui:** wrap log lines to width in logs tab ([24fd3a5](https://github.com/MunifTanjim/argus/commit/24fd3a5e8151cd51262a7650a0c2b739eca24fd8))


### Performance Improvements

* **antigravity:** cache history session listing ([55e63ae](https://github.com/MunifTanjim/argus/commit/55e63ae15246be8618c2d31697215c99a73eebd0))
* **antigravity:** tail transcript incrementally ([870f1ba](https://github.com/MunifTanjim/argus/commit/870f1ba5d441b683b3bbe330c43ea144073967d8))
* **claudecode:** cache history session listing ([9ef831e](https://github.com/MunifTanjim/argus/commit/9ef831e9a75216ad186f91b978c840eefa5519e4))
* **codex:** cache history session listing ([d383894](https://github.com/MunifTanjim/argus/commit/d38389431da9ee7402c5ae93535f0424f390510a))
* **codex:** tail rollout incrementally ([63a8255](https://github.com/MunifTanjim/argus/commit/63a8255c817093d70c1e3b58c7661d5eb61d72ec))

## [0.0.9](https://github.com/MunifTanjim/argus/compare/0.0.8...0.0.9) (2026-07-09)


### Features

* **docs:** homepage tui/app showcase and revamp ([a46b12c](https://github.com/MunifTanjim/argus/commit/a46b12c59d242e0895276ed1302694744f7e0926))
* **tui:** improve layout and spacing ([b8c1bbe](https://github.com/MunifTanjim/argus/commit/b8c1bbe797dcde4f01cfabcd75c452a1bed1a77b))
* virtual terminal emulator for live screen ([f963ca3](https://github.com/MunifTanjim/argus/commit/f963ca316d0e1e29c2351829136999d49b1e5e59))


### Bug Fixes

* **claude:** accept input for new/empty sessions ([02ced2b](https://github.com/MunifTanjim/argus/commit/02ced2bca6709441154015df27975be9e0d21bc8))
* tweak push notification delivery and ux on cold start ([65a588b](https://github.com/MunifTanjim/argus/commit/65a588b0916c5cd2c7a81e87612b8226d873ea4c))

## [0.0.8](https://github.com/MunifTanjim/argus/compare/0.0.7...0.0.8) (2026-07-08)


### Features

* add command - spawn ([3bde4bc](https://github.com/MunifTanjim/argus/commit/3bde4bc5ef4c9a79dad7d961fd94c892bc658956))
* auto-close desktop alerter after 30 minutes ([3117e0e](https://github.com/MunifTanjim/argus/commit/3117e0e102dd2f2825f1b098274b363029e554ce))

## [0.0.7](https://github.com/MunifTanjim/argus/compare/0.0.6...0.0.7) (2026-07-06)


### Features

* **antigravity:** add initial adapter ([8cc773f](https://github.com/MunifTanjim/argus/commit/8cc773f2732b22fba45c598efb588beef3e825f0))
* **app:** delay mobile push notifications ([d22e26d](https://github.com/MunifTanjim/argus/commit/d22e26d9a9465864753caf3d768e247a4c238901))
* choose agent when spawning a session ([2ba126d](https://github.com/MunifTanjim/argus/commit/2ba126dff3d2da765832fea10f217db58e1ee843))
* **claude:** emit shell and skill chunks ([062a726](https://github.com/MunifTanjim/argus/commit/062a726ecac1e1da5b901c3b1eb4b52fee2bc695))
* **claude:** render teammate messages ([b0c081e](https://github.com/MunifTanjim/argus/commit/b0c081e32e0ecc0bf0079d20aa06693a5f1793c9))
* **claude:** render tool items with a tool registry ([cc81906](https://github.com/MunifTanjim/argus/commit/cc81906e104e81a73e6b0c8cf486fbd39b1b5465))
* **codex:** add initial adapter ([e519056](https://github.com/MunifTanjim/argus/commit/e5190561a8ae40b9b5669c0377688f9bc822b0de))
* **codex:** render tool items with a tool registry ([13266a2](https://github.com/MunifTanjim/argus/commit/13266a222f9dd2787c1e1256225c886f07729452))
* compute model name and color server-side ([a1e9572](https://github.com/MunifTanjim/argus/commit/a1e9572ffd33a9a382f3af860203cd4e818fbfd6))
* multi-agent history tab (codex + antigravity) ([5a072a6](https://github.com/MunifTanjim/argus/commit/5a072a67aebe325f5a460fc98f072f2dc8c746d3))
* prepare hook handler system for multiple agents ([80befe9](https://github.com/MunifTanjim/argus/commit/80befe952b8b8d16e79a5c6f08ee7126897bebe8))
* reconcile hooks on embedded node startup ([7a13c76](https://github.com/MunifTanjim/argus/commit/7a13c763847073d87c9f176ee38bdcd2a677367b))
* show session agent on cards ([6ca898b](https://github.com/MunifTanjim/argus/commit/6ca898b73f11a1a8f306ce5384c9874e060b1e21))
* **tui:** show subagent prompt as first drill step ([ac911e0](https://github.com/MunifTanjim/argus/commit/ac911e07eb69ec07bbdc6eac6a11fe59a84a1756))


### Bug Fixes

* **claude:** fix ExitPlanMode response for latest claude ([6f19262](https://github.com/MunifTanjim/argus/commit/6f1926240c62c76fca64a410f373227a58f737e6))
* **claude:** render skill tool properly ([115372e](https://github.com/MunifTanjim/argus/commit/115372ee219434f39ca9322faafbfaced6b09f31))
* sync PermissionRequest interaction timeout with hook timeout ([0ade914](https://github.com/MunifTanjim/argus/commit/0ade914ee3d817892370842fe35cb7ccda512120))
* **tui:** collapse user chunks by wrapped line count ([866f465](https://github.com/MunifTanjim/argus/commit/866f46509dac679b58990c85c6dedb1debf985f1))
* **tui:** correct scroll bounds at transcript and detail extremes ([327767c](https://github.com/MunifTanjim/argus/commit/327767c1a5df9237b6d7d316d157335f6bb3d603))
* **tui:** re-anchor detail cursor to viewport after ctrl+u/d ([1381a6a](https://github.com/MunifTanjim/argus/commit/1381a6a1ffba0f28213db82421a93c0d8b4472ed))
* **tui:** return to originating page when leaving live screen ([de61443](https://github.com/MunifTanjim/argus/commit/de614438a4b2b2a505624487632121846ec3428d))

## [0.0.6](https://github.com/MunifTanjim/argus/compare/0.0.5...0.0.6) (2026-07-03)


### Features

* **app:** improve live screen view ([c0b4c42](https://github.com/MunifTanjim/argus/commit/c0b4c4253a2833d8be53ad72ba18224f1d2b37bd))
* **claudecode:** raise PermissionRequest hook timeout to 25 minutes ([8a99703](https://github.com/MunifTanjim/argus/commit/8a99703eb9d5579c645dddd057fe1619d84ef54d))
* **claudecode:** show session recaps in the transcript ([f385bb5](https://github.com/MunifTanjim/argus/commit/f385bb5dd04eae63fe366dbe24698477c3cf7c04))
* **claudecode:** support opening running subagents ([d3ed287](https://github.com/MunifTanjim/argus/commit/d3ed2871b9bee275f562b6bd7be853d8b928cd09))
* reduce Web Push TTL to 30 minutes ([fd5e2e2](https://github.com/MunifTanjim/argus/commit/fd5e2e230ee89ea63842dba266bd9659b227df66))
* render system chunks as bordered cards ([48161a5](https://github.com/MunifTanjim/argus/commit/48161a5f6149499976f468b7e9ceaf9a970ac1a4))
* **tui:** show full output in expanded ai chunks ([d6c7652](https://github.com/MunifTanjim/argus/commit/d6c765239b961a5d1c06b00e5e23ff64cc7569af))


### Bug Fixes

* **claudecode:** handle /clear transcript swap correctly ([1ad0556](https://github.com/MunifTanjim/argus/commit/1ad055606ef9cba1925945c5026878242d2ac59b))
* **claudecode:** mark resumed sessions as awaiting input ([e170294](https://github.com/MunifTanjim/argus/commit/e1702947ef6cebbc1db5aff170321a4dda16a94e))
* **tui:** dedupe project cwds in spawn picker ([c3dde7c](https://github.com/MunifTanjim/argus/commit/c3dde7ca0f926eb08583416b9229eac9d36014f0))
* **tui:** show clock times in viewer local timezone ([7689b86](https://github.com/MunifTanjim/argus/commit/7689b8670d0586d9bfbc17223ca446a0a1697ded))

## [0.0.5](https://github.com/MunifTanjim/argus/compare/0.0.4...0.0.5) (2026-07-02)


### Features

* add command - config dir ([9bb7cf4](https://github.com/MunifTanjim/argus/commit/9bb7cf4044aa5fadade2283eb1d47a3880ba5f79))
* add global --no-config flag ([7c2b4b8](https://github.com/MunifTanjim/argus/commit/7c2b4b8897bce3ecaba529b7cb4af17c45f669e0))
* add tunnel provider - external ([87972fd](https://github.com/MunifTanjim/argus/commit/87972fdabc14de2add53c896b37888c2fc8d1ac3))
* add tunnel provider - zrok ([ed096ea](https://github.com/MunifTanjim/argus/commit/ed096eac6c77fb319e2781b22d764feaebcd2cb2))
* **app:** support ssh connection ([77813af](https://github.com/MunifTanjim/argus/commit/77813afbc8a03c0a87b38fedb2610eb24eb7ca54))
* log hook event name on rpc request line ([9c042be](https://github.com/MunifTanjim/argus/commit/9c042be7608eeec442f91628b8e59e7b80e02e0c))
* **tui:** add embedded-node logs tab ([9564e9d](https://github.com/MunifTanjim/argus/commit/9564e9dde18c934daaf7a4395b1df243ed64f174))


### Bug Fixes

* detach desktop notify from caller ctx ([e1dd467](https://github.com/MunifTanjim/argus/commit/e1dd4673f01bda931a26db9b4aced2fff264d4dc))
* fire desktop notification from embedded node ([a58b688](https://github.com/MunifTanjim/argus/commit/a58b688e70d398d60557e312a1c2210790e9c437))
* print public url for cloudflare quick tunnel ([54b54a6](https://github.com/MunifTanjim/argus/commit/54b54a63ea890013584588b09f9ef0979de154ab))
* **tui:** scroll a too-tall prompt body in the focused dock ([5e4c0da](https://github.com/MunifTanjim/argus/commit/5e4c0da44b4d1fd60726f13c293f15d399b7a6cd))

## [0.0.4](https://github.com/MunifTanjim/argus/compare/0.0.3...0.0.4) (2026-06-29)


### Features

* add server.info with version and connected nodes ([2977358](https://github.com/MunifTanjim/argus/commit/29773583d86f3b5788068ccf189f642374c1912f))
* add upgrade command ([7f10f5d](https://github.com/MunifTanjim/argus/commit/7f10f5d0bd19f01079b29405151213fd3a4ab207))
* gate spawn-session on per-node tmux availability ([68cfb18](https://github.com/MunifTanjim/argus/commit/68cfb18004e3b7e3370d42e491d4fd99e8fd9671))
* spawn new sessions with a dir picker and initial prompt ([f95e1af](https://github.com/MunifTanjim/argus/commit/f95e1aff41bfebc65019f8d2aeaec7744b3d50b9))


### Bug Fixes

* **push:** recover from gone endpoints by minting a fresh one ([48dfd9b](https://github.com/MunifTanjim/argus/commit/48dfd9b6261c7e188f66e6797233764f09124c65))

## [0.0.3](https://github.com/MunifTanjim/argus/compare/0.0.2...0.0.3) (2026-06-28)


### Features

* add desktop notification for macOS ([e8dbef8](https://github.com/MunifTanjim/argus/commit/e8dbef811f0841a40ac736f21c7aec24062cbcae))
* **gateway:** heartbeat node uplinks to detect half-open links ([f67ea0f](https://github.com/MunifTanjim/argus/commit/f67ea0f81b808fc9eea5bf17918fd52042a0561a))
* support non-tmux claude sessions ([9688398](https://github.com/MunifTanjim/argus/commit/96883981a8873bb9d61aa14087bc82c8d5b25f62))
* **tui:** smarter node startup when you open the dashboard ([5ecd3b9](https://github.com/MunifTanjim/argus/commit/5ecd3b96e0e478ac82f9c306946eec560e5b272a))


### Bug Fixes

* **config:** add fallback when XDG runtime dir is unavailable ([65314c3](https://github.com/MunifTanjim/argus/commit/65314c383d1e907bbe8a81ac0e83152339451ab5))

## [0.0.2](https://github.com/MunifTanjim/argus/compare/0.0.1...0.0.2) (2026-06-25)


### Features

* **adapter/claudecode:** lazy transcript view + ReadSubagentView for nested drilling ([8a32521](https://github.com/MunifTanjim/argus/commit/8a3252162fbf68b31f666116fe0964608f1413c7))
* **adapter/claudecode:** link nested subagents in streaming, capped at depth 5 ([645aed0](https://github.com/MunifTanjim/argus/commit/645aed04df5c90c5957589d4b286344c19e5b996))
* **node:** historyTranscript fetches nested subagent by agent_id ([5a677bc](https://github.com/MunifTanjim/argus/commit/5a677bc7585b5c37d0b1f1b37400058dae79f83a))
* **parser:** nested subagent refs, spawnDepth, single-file read ([8327959](https://github.com/MunifTanjim/argus/commit/832795993504af63d044ad204716e734fbab1a32))
* **tui:** add g/G and ctrl-d/ctrl-u navigation to session and history lists ([0a16bf6](https://github.com/MunifTanjim/argus/commit/0a16bf68a99564fa98dc908b02fff54a094f7010))
* **tui:** drill into nested subagents in history sessions ([e8f2eaf](https://github.com/MunifTanjim/argus/commit/e8f2eaf7ede4984c257f21d1b2ad399c120e1c45))
* **tui:** group history projects by node with per-node headers ([c13a785](https://github.com/MunifTanjim/argus/commit/c13a78599a0be570c04242de1b6f8caed922eaa9))
* **tui:** pre-expand Output items in subagent transcript view ([76e8142](https://github.com/MunifTanjim/argus/commit/76e8142a05776d3d211ff5c2396a6c5f87374a28))
* **tui:** show node on awaiting-input session cards ([129475f](https://github.com/MunifTanjim/argus/commit/129475f8b57fa10574c348e8a37de3ff12dface2))
* update the logo ([2cb7415](https://github.com/MunifTanjim/argus/commit/2cb7415367d8844d1c99db87f4671a61969f0ed9))


### Bug Fixes

* **adapter/claudecode:** read subagent file with sidechain cleared in FindToolDetail ([d02bed1](https://github.com/MunifTanjim/argus/commit/d02bed1c55d17b57d6fc1c798bd8b1da0b8d3a0d))


### Performance Improvements

* make gateway fanout calls concurrent ([d2dde11](https://github.com/MunifTanjim/argus/commit/d2dde110bf08a33b5a1f41ed1f6515d97b29ff82))

## 0.0.1 (2026-06-24)


### Features

* argus CLI ([d51f32e](https://github.com/MunifTanjim/argus/commit/d51f32ea2dcf4ccb22811256adc0203414632711))
* claude code observe adapter ([918d697](https://github.com/MunifTanjim/argus/commit/918d697cb18e0cdf32727b88f936e9e0cb46c536))
* flutter mobile companion app ([26360c6](https://github.com/MunifTanjim/argus/commit/26360c61bf974f01a2d9e564a57bfaffcef68dad))
* remote gateway, tunnels and pairing ([0354f34](https://github.com/MunifTanjim/argus/commit/0354f34f4ca2c41ea30df08104dcef1ab4951cec))
* session registry and discovery core ([f2743e2](https://github.com/MunifTanjim/argus/commit/f2743e227c7f92741b783308d7a6d18a22f30f30))
* terminal UI client ([c95b16c](https://github.com/MunifTanjim/argus/commit/c95b16cf9927d820c7464f9f4a360d9901eceae5))


### Continuous Integration

* add pipeline for release and publish ([7ea8998](https://github.com/MunifTanjim/argus/commit/7ea8998dd3ed8fc44932adbcfdfb1b3d2ab596cf))
