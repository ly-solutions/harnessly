-- compat: previous

-- HRN-1994: from 04:00 to 11:00 MSK on 05.12 the feed got a line for every run that found no ready machine.
-- Those lines said nothing the person could act on; the runs are retried instead (requeueStranded).
DELETE FROM dot_messages
WHERE role = 'dot'
  AND body IN ('Метис не смог завершить проверку. Результат этой проверки недоступен.',
               'Метис не смог выполнить проверку: Claude сейчас недоступен.');
