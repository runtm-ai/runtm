'use client';

import { create } from 'zustand';
import * as actions from '@/components/pages/home/actions';
import type { Item, ItemCreate, ItemUpdate } from '@/types';

type ItemsStore = {
  items: Item[];
  isLoading: boolean;
  error: string | null;
  fetchItems: () => Promise<void>;
  createItem: (data: ItemCreate) => Promise<void>;
  updateItem: (id: string, data: ItemUpdate) => Promise<void>;
  deleteItem: (id: string) => Promise<void>;
  toggleComplete: (id: string) => Promise<void>;
  clearError: () => void;
};

// Use the template's real server actions, not mocked API responses.
export const useItemsStore = create<ItemsStore>((set, get) => {
  const refresh = async (mutation?: () => Promise<unknown>) => {
    set({ isLoading: true, error: null });
    try {
      await mutation?.();
      const { items } = await actions.getItems();
      set({ items });
    } catch (error) {
      set({ error: error instanceof Error ? error.message : String(error) });
    } finally {
      set({ isLoading: false });
    }
  };
  return {
    items: [],
    isLoading: false,
    error: null,
    fetchItems: () => refresh(),
    createItem: (data) => refresh(() => actions.createItem(data)),
    updateItem: (id, data) => refresh(() => actions.updateItem(id, data)),
    deleteItem: (id) => refresh(() => actions.deleteItem(id)),
    toggleComplete: (id) =>
      refresh(() => {
        const item = get().items.find((candidate) => candidate.id === id);
        if (!item) throw new Error(`Item ${id} not found`);
        return actions.toggleItemComplete(id, item.completed);
      }),
    clearError: () => set({ error: null }),
  };
});
