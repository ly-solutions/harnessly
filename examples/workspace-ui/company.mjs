// Build with Node in your own deployment environment. No SDK import.
export default function activate(api) {
  const portal = process.env.COMPANY_PORTAL || 'https://infra.example.org';
  if (api.has('machines.offline')) {
    api.text.override('machines.offline.description',
      'Start **your VM** in the [company portal](' + portal + '/help). Existing chats are still available.');
    api.slots.register('machines.offline.actions', {type:'link', label:'Open console', href:portal});
    api.when({locale:'ru'}, ru => {
      ru.text.override('machines.offline.description',
        'Запустите **свою VM** в облачной консоли. [Инструкция по запуску](' + portal + '/help) поможет подключиться.');
      ru.slots.register('machines.offline.actions', {type:'link', label:'Открыть консоль', href:portal});
    });
  }
}
