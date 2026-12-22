// The line under a setting that says for which machines its value holds, with the way to keep it on this one or to give
// it to all of the person's machines. A setting nobody chose, and one on a machine that has no others, has no line.
import { createContext, useContext } from 'react';
import {
  PLACE,
  type ISettingPlace,
  type TPlace,
  type TSettingPlaces,
} from '@/next/features/settings/places-api';
import { t } from '@/next/i18n';

export interface ISettingPlaces {
  places: TSettingPlaces;
  /** The key of the setting that is being put. */
  busy: string | null;
  onPut: (key: string, to: TPlace) => void;
}

const none: ISettingPlaces = { places: {}, busy: null, onPut: () => undefined };

const PlacesContext = createContext<ISettingPlaces>(none);
export const SettingPlacesProvider = PlacesContext.Provider;

const worthALine = (place: ISettingPlace): boolean =>
  place.text !== '' && (place.from === 'pinned' || (place.from !== 'default' && place.can.length > 0));

const ACTION = {
  [PLACE.here]: 'next.settingPlace.here',
  [PLACE.all]: 'next.settingPlace.all',
  [PLACE.back]: 'next.settingPlace.back',
} as const;

export const SettingPlace = ({ setting }: { setting: string }) => {
  const { places, busy, onPut } = useContext(PlacesContext);
  const place = places[setting];
  if (!place || !worthALine(place)) return null;
  return (
    <span className="hx-set__chg" data-place={place.from}>
      {place.text}
      {place.can.map((to) => (
        <button
          key={to}
          type="button"
          className="hx-set__chg-undo"
          disabled={busy !== null}
          onClick={() => onPut(setting, to)}
        >
          {t(ACTION[to])}
        </button>
      ))}
    </span>
  );
};
