import 'package:flutter/material.dart';

import 'external_url.dart';
import 'responsive.dart';
import 'top_bar.dart';

const _privacyUrl = 'https://argus.muniftanjim.dev/privacy';
const _projectUrl = 'https://github.com/MunifTanjim/argus';

class AboutScreen extends StatelessWidget {
  const AboutScreen({super.key});

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: const TopBar(title: Text('About')),
      body: SafeArea(
        top: false,
        child: CenteredBody(
          child: ListView(
            padding: const EdgeInsets.symmetric(vertical: 8),
            children: [
              ListTile(
                leading: const Icon(Icons.privacy_tip_outlined),
                title: const Text('Privacy Policy'),
                subtitle: const Text('Read the privacy policy'),
                trailing: const Icon(Icons.open_in_new, size: 18),
                onTap: () => openExternalUrl(_privacyUrl),
              ),
              ListTile(
                leading: const Icon(Icons.description_outlined),
                title: const Text('Open Source Licenses'),
                subtitle: const Text('Licenses of the bundled software'),
                trailing: const Icon(Icons.chevron_right),
                onTap: () => Navigator.of(context).push(
                  MaterialPageRoute<void>(
                    builder: (context) => ColoredBox(
                      color: Theme.of(context).scaffoldBackgroundColor,
                      // Keeps the licenses from scrolling behind Android's
                      // system buttons.
                      child: const SafeArea(
                        top: false,
                        child: LicensePage(
                          applicationName: 'Argus',
                          applicationLegalese:
                              '© 2026 Munif Tanjim · MIT License',
                        ),
                      ),
                    ),
                  ),
                ),
              ),
              ListTile(
                leading: const Icon(Icons.code),
                title: const Text('Source Code'),
                subtitle: const Text('github.com/MunifTanjim/argus'),
                trailing: const Icon(Icons.open_in_new, size: 18),
                onTap: () => openExternalUrl(_projectUrl),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
